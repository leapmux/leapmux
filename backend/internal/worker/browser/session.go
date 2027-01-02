package browser

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"

	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/util/ctxutil"
)

const (
	// MaxPages caps the pages of one session.
	MaxPages = 16
	// defaultViewportWidth and defaultViewportHeight are a session's page
	// size until a user or an agent changes it.
	defaultViewportWidth  = 1280
	defaultViewportHeight = 800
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

// reopenState tracks the automatic reopen of a session whose last page went
// away (reopenLastPage). reopened is the page that the last reopen opened until
// it loads; reopenStatus is the status message projected by State() while set;
// reopenCancel cancels an in-flight reopen on suspend or close. Guarded by
// Session.mu.
type reopenState struct {
	reopened     *Page
	reopenStatus string
	reopenCancel context.CancelFunc
}

// Session is one BROWSER tab: one Chromium browser context with its pages.
type Session struct {
	identity *SessionIdentity
	m        *Manager
	tabID    string

	// actionMu serializes every action and every picker change of the
	// session. Each action checks the controller under it, so an agent action
	// never runs under USER. A control change does not take it: taking control
	// cancels the agent's action in flight, which holds it. Reads also run independently.
	// An action can run for a long time, so a caller whose context can end locks it
	// with that context.
	actionMu ctxutil.Mutex

	mu                 sync.Mutex
	status             leapmuxv1.BrowserSessionStatus
	statusMessage      string
	installCommand     string
	restartID          string
	suspensions        int // Detached browser contexts whose release is still running.
	closed             bool
	key                SessionKey
	url                string
	controller         leapmuxv1.BrowserController
	controllerRevision uint64
	viewport           *leapmuxv1.BrowserViewport

	// proc runs the session while it is open; contextID is its browser
	// context and holds this tab's pages.
	proc             *browserProcess
	contextID        cdp.BrowserContextID
	proxy            *EgressProxy
	profileSlot      *profileProcessSlot
	profileSessionID string
	profileGrant     profileAccessGrant
	boundAgentID     string
	// route carries the proxy's connections through the network Worker of a
	// routed session; nil for a session that dials from this Worker.
	route *sessionRoute
	// routeError is projected into BrowserState with top precedence.
	routeError *RouteError

	pages           map[string]*Page
	pageOpenings    map[*pageOpening]struct{}
	active          string
	activeRevision  uint64
	nextPage        int
	opening         chan struct{}
	openingLoss     *pageLoss
	openFlight      *sessionOpen
	openInvalidated chan struct{}
	subscribers     map[chan struct{}]struct{}

	// refs maps the session's refs to nodes and owns frame->loader mappings; it
	// has its own lock.
	refs *RefTable

	// popup is the <select> popup that the user opened; nil when none is.
	popup *popup

	// activity is the session's activity log (activity.go). Guarded by mu.
	activity *ring[*leapmuxv1.BrowserActivityEntry]

	// agentCancel ends the context of the agent action in flight; taking
	// control calls it with errUserTookControl. Guarded by mu.
	agentCancel context.CancelCauseFunc

	// cdp is the session's raw CDP endpoint (cdpproxy.go). Guarded by mu.
	cdp *cdpEndpoint

	pickerState
	recordingState
	downloadState
	inputState
	handoffState
	screencastState
	windowState
	reopenState
}

func newSession(m *Manager, key SessionKey) *Session {
	status := leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
	var restartID string
	if key.Restored {
		status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
		restartID = rand.Text()
	}
	controller := leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	if key.OwnerTabID != "" && key.ProfileID == "" {
		controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	}
	url := key.URL
	if url == "" {
		url = AboutBlank
	}
	return &Session{
		identity:        new(SessionIdentity),
		m:               m,
		tabID:           key.TabID,
		openInvalidated: make(chan struct{}),
		key:             key,
		url:             url,
		status:          status,
		restartID:       restartID,
		controller:      controller,
		boundAgentID:    key.BoundAgentID,
		viewport:        &leapmuxv1.BrowserViewport{Width: defaultViewportWidth, Height: defaultViewportHeight, DeviceScaleFactor: 1},
		pages:           map[string]*Page{},
		subscribers:     map[chan struct{}]struct{}{},
		refs:            NewRefTable(),
		activity:        newRing[*leapmuxv1.BrowserActivityEntry](maxActivityEntries),
		picks:           newRing[*leapmuxv1.BrowserPick](maxPicks),
		pickSubscribers: map[chan *leapmuxv1.BrowserPick]struct{}{},
		sourceMaps:      newSourceMaps(),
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

// LifecycleSnapshot holds the browser context evidence used to review Worker shutdown.
type LifecycleSnapshot struct {
	Identity   *SessionIdentity
	Generation string
	Live       bool
}

// SessionIdentity distinguishes registrations of the same tab, even
// before a browser opens. Distinct markers must have distinct addresses.
type SessionIdentity struct{ _ byte }

// LifecycleSnapshot reads the current browser generation without opening the session.
func (s *Session) LifecycleSnapshot() (LifecycleSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.opening != nil || s.suspensions != 0 {
		return LifecycleSnapshot{}, errors.New("the browser session is changing")
	}

	live := s.proc != nil && (s.contextID != "" || s.profileSlot != nil) && !ended(s.proc.exited)
	switch s.status {
	case leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY:
		if live {
			return LifecycleSnapshot{Identity: s.identity, Generation: s.restartID, Live: true}, nil
		}
	case leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING,
		leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED,
		leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE:
		// Registration can set STARTING before any operation asks for a browser context.
		if s.proc == nil && s.contextID == "" {
			return LifecycleSnapshot{Identity: s.identity, Generation: s.restartID}, nil
		}
	case leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNSPECIFIED:
	}
	return LifecycleSnapshot{}, errors.New("cannot verify the browser session state")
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
	page := s.readyPageLocked(s.active)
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
	moved := s.castWantedLocked() && s.cast.page != s.readyPageLocked(s.active)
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

// statusMessageLocked projects the session's status message with fixed
// precedence: routeError > lifecycle statusMessage > reopenStatus >
// recordingStatus. The caller holds mu.
func (s *Session) statusMessageLocked() string {
	switch {
	case s.routeError != nil:
		return s.routeError.Error()
	case s.statusMessage != "":
		return s.statusMessage
	case s.reopenStatus != "":
		return s.reopenStatus
	case s.recordingStatus != "":
		return s.recordingStatus
	default:
		return ""
	}
}

// State is the live state of the tab.
func (s *Session) State() *leapmuxv1.BrowserState {
	s.mu.Lock()
	defer s.mu.Unlock()
	state := &leapmuxv1.BrowserState{
		TabId:            s.tabID,
		Status:           s.status,
		StatusMessage:    s.statusMessageLocked(),
		ActivePageId:     s.active,
		Controller:       s.controller,
		Viewport:         proto.CloneOf(s.viewport),
		ProfileId:        s.key.ProfileID,
		ProfileSessionId: s.profileSessionID,
		BoundAgentId:     s.boundAgentID,
	}
	if s.status == leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_UNAVAILABLE {
		state.InstallCommand = s.installCommand
	}
	state.Pages = s.pageInfosLocked()
	if active := s.selectablePageLocked(s.active); active != nil && active.dialog != nil {
		state.Dialog = proto.CloneOf(active.dialog)
	}
	if active := s.readyPageLocked(s.active); active != nil && active.chooser != nil {
		state.FileChooser = active.chooser.state()
	}
	if s.picker != nil {
		state.PickerActivationId = s.picker.id
	}
	if s.popup != nil && s.popup.page.id == s.active {
		state.SelectPopup = proto.CloneOf(s.popup.state)
	}
	state.ActivitySeq = s.activity.lastSeq()
	state.DownloadsSeq = s.downloadsSeq
	if e := s.routeError; e != nil && !e.Refused() {
		state.UnreachableNetworkWorkerId = e.NetworkWorkerID
	}
	if s.recording != nil {
		state.RecordingId = s.recording.id
	}
	if s.handoff != nil {
		state.Handoff = proto.CloneOf(s.handoff.request)
	}
	state.WindowSupported = s.windowSupportedLocked()
	state.WindowShown = s.shownPage != nil
	state.RestartId = s.restartID
	return state
}

// Pages are the session's pages in the order of their ids.
func (s *Session) Pages() []*leapmuxv1.BrowserPage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pageInfosLocked()
}

// pageVisibleLocked reports whether a page appears in BrowserState: ready pages
// always appear; a preparing popup appears once it has an open dialog or is
// selected as the active page.
func (s *Session) pageVisibleLocked(p *Page) bool {
	return p != nil && (!p.preparing || p.dialog != nil || s.active == p.id)
}

func (s *Session) pageInfosLocked() []*leapmuxv1.BrowserPage {
	var pages []*Page
	for _, p := range s.pages {
		if s.pageVisibleLocked(p) {
			pages = append(pages, p)
		}
	}
	sort.Slice(pages, func(i, j int) bool { return pages[i].number < pages[j].number })
	var infos []*leapmuxv1.BrowserPage
	for _, page := range pages {
		info := page.infoLocked()
		if page.preparing {
			info.Loading = true
		}
		infos = append(infos, info)
	}
	return infos
}

func (s *Session) readyPageLocked(pageID string) *Page {
	if p := s.pages[pageID]; p != nil && !p.preparing {
		return p
	}
	return nil
}

func (s *Session) readyPageCountLocked() int {
	n := 0
	for _, p := range s.pages {
		if !p.preparing {
			n++
		}
	}
	return n
}

func (s *Session) selectablePageLocked(pageID string) *Page {
	if p := s.pages[pageID]; s.pageVisibleLocked(p) {
		return p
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

func (s *Session) readyPagesLocked() []*Page {
	out := make([]*Page, 0, len(s.pages))
	for _, p := range s.pages {
		if !p.preparing {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].number < out[j].number })
	return out
}

func (s *Session) allPagesSortedLocked() []*Page {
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
	if err == nil && p.preparing {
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

// EnsureOpen makes the session ready: it starts the browser when none runs,
// opens the session's browser context through its own egress proxy, and opens
// the first page at the stored URL. Concurrent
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
		failure, unavailableBrowser := errors.AsType[*UnavailableError](err)
		if unavailableBrowser && failure.InstallCommand != "" {
			slog.Warn("The Worker browser needs setup", "reason", failure.Reason)
		}
		s.mu.Lock()
		if invalid := s.openErrorLocked(flight); invalid != nil {
			err = invalid
			if s.m.ctx.Err() != nil {
				err = ErrShutdown
			}
		} else if err != nil {
			s.status = sessionStatusOf(err)
			s.installCommand = ""
			if unavailableBrowser {
				s.installCommand = failure.InstallCommand
			}
			if route, ok := errors.AsType[*RouteError](err); ok {
				s.routeError = route
				s.statusMessage = ""
			} else {
				s.routeError = nil
				s.statusMessage = err.Error()
				if unavailableBrowser {
					switch {
					case failure.tabReason != "":
						s.statusMessage = failure.tabReason
					case failure.InstallCommand != "":
						s.statusMessage = failure.Reason
					}
				}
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
// leaves no route, listener, browser context,
// or page.
//
// A routed session opens its route first, before it starts the browser: a
// network Worker that is offline fails the open without a browser start. Its
// proxy then dials through the route instead of the Worker's own dialer.
func (s *Session) open(ctx context.Context, flight *sessionOpen) (err error) {
	var route *sessionRoute
	if !s.key.Offline {
		route, err = s.openRoute(ctx, flight)
		if err != nil {
			return err
		}
	}
	var proc *browserProcess
	dial := s.m.cfg.Dialer.Dial
	if route != nil {
		dial = route.Dial
	}
	var proxyOpts []EgressProxyOption
	if s.key.Offline {
		proxyOpts = append(proxyOpts, WithOffline(s.key.Documents))
	}
	proxy := NewEgressProxy(dial, proxyOpts...)
	var contextID cdp.BrowserContextID
	var profileSlot *profileProcessSlot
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
		openResources{m: s.m, proc: proc, contextID: contextID, proxy: proxy, route: route, profileSlot: profileSlot}.release()
	}()
	if s.key.ProfileID == "" {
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
	if s.key.ProfileID != "" {
		profileSlot, err = s.m.startProfileProcess(ctx, s, proxyURL)
		if err != nil {
			return err
		}
		proc = profileSlot.proc
	} else {
		if err := s.checkOpening(ctx, flight, proc); err != nil {
			return err
		}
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
	if ended(proc.conn.Done()) {
		s.mu.Unlock()
		return cdpconn.ErrClosed
	}
	if err := s.publishPageLocked(opening, first); err != nil {
		s.mu.Unlock()
		return err
	}
	refreshTitle := first.hasLoadedTitleStageLocked()
	s.proc = proc
	s.contextID = contextID
	s.profileSlot = profileSlot
	if profileSlot != nil {
		s.profileSessionID = rand.Text()
	}
	s.proxy = proxy
	s.route = route
	s.routeError = nil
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
	if profileSlot != nil {
		s.m.mu.Lock()
		if s.m.profileProcs[s.key.ProfileID] == profileSlot {
			s.m.scheduleProfileIdleLocked(profileSlot)
		}
		s.m.mu.Unlock()
	}
	if refreshTitle {
		first.scheduleTitleRefresh()
	}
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
			DisposeOnDetach: new(true),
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

var errSessionSuspended = &RefusedError{Message: "the browser tab was suspended"}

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

// pageOpening reserves one pre-attach page slot and records a target end before
// the target is attached as a Page in s.pages.
type pageOpening struct {
	proc       *browserProcess
	target     target.ID
	ended      bool
	end        pageEnd
	targetInfo *target.Info
	// browserTargetURL holds the last URL confirmed by a Target event
	// (targetCreated or targetInfoChanged), never a Target.getTargetInfo poll.
	browserTargetURL string
	metadataRevision uint64
	cleanupPending   bool
	// waitingFor owns a popup until its initial session open publishes.
	waitingFor *sessionOpen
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
		p.title = stripNUL(info.Title)
	}
	if opening.browserTargetURL != "" && opening.browserTargetURL == p.url {
		p.browserTargetURL = opening.browserTargetURL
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
		if s.picker != nil && s.picker.page.id != pageID {
			picker := s.clearPickerLocked()
			s.finishPickerAsync(picker)
		}
		s.active = pageID
		s.activeRevision++
		if page := s.readyPageLocked(pageID); page != nil && page.committedURL != "" {
			s.url = page.committedURL
		}
	}
}

// pageByTargetLocked returns the page (ready or preparing) whose target is
// targetID, or nil. The caller holds s.mu.
func (s *Session) pageByTargetLocked(targetID target.ID) *Page {
	for _, p := range s.pages {
		if p.targetID == targetID {
			return p
		}
	}
	return nil
}

// readyPageByTargetLocked returns the published (non-preparing) page whose
// target is targetID, or nil. The caller holds s.mu.
func (s *Session) readyPageByTargetLocked(targetID target.ID) *Page {
	for _, p := range s.pages {
		if !p.preparing && p.targetID == targetID {
			return p
		}
	}
	return nil
}

// pageByTargetOrChildLocked returns the published page whose target or attached
// child target (such as an out-of-process iframe) is targetID, or nil.
// The caller holds s.mu.
func (s *Session) pageByTargetOrChildLocked(targetID target.ID) *Page {
	if p := s.readyPageByTargetLocked(targetID); p != nil {
		return p
	}
	for _, p := range s.pages {
		if p.preparing {
			continue
		}
		for _, child := range p.children {
			if child.targetID == targetID {
				return p
			}
		}
	}
	return nil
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
		// Target.createTarget can launch Chromium's first renderer process, so it
		// needs the same startup budget as createBrowserContext rather than the
		// shorter pageCallTimeout used for bookkeeping on an existing page.
		createCtx, cancel := context.WithTimeout(s.m.ctx, defaultStartTimeout)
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
	if err := URLAllowedForMode(url, s.key.Offline); err != nil {
		return nil, err
	}
	params := &target.CreateTargetParams{URL: AboutBlank, BrowserContextID: contextID}
	if proc.windowed {
		// Each page gets a window of its own, which opens minimized and
		// without the focus where the browser supports it; attachPage
		// minimizes it in any case (window.go).
		params.NewWindow = new(true)
		params.WindowState = target.WindowStateMinimized
		params.Focus = new(false)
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
		// commits url before the first action. It does not wait for the
		// page load, so a slow page does not hold the session in STARTING.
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
	viewport := proto.CloneOf(s.viewport)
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
	if err := proc.conn.Call(ctx, "", target.CommandAttachToTarget, &target.AttachToTargetParams{TargetID: targetID, Flatten: new(true)}, &attached); err != nil {
		return nil, fmt.Errorf("attach to a page: %w", err)
	}
	s.mu.Lock()
	s.nextPage++
	number := s.nextPage
	s.mu.Unlock()
	return newPage(s, proc, number, targetID, string(attached.SessionID)), nil
}

// ptr returns a pointer to v, for the optional fields of cdproto's params.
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
	endedHandoffID := s.endHandoffLocked()
	if held.proc != nil {
		s.restartID = rand.Text()
	}
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED
	s.statusMessage = message
	// Ephemeral endpoints survive a restart. A profile's endpoint belongs
	// to the grant for the generation that just detached.
	var disconnectCDP func()
	if s.key.ProfileID != "" {
		disconnectCDP = s.detachCDPLocked(cdpReasonBrowserStopped)
	} else {
		disconnectCDP = s.disconnectCDPClientsLocked(cdpReasonBrowserStopped)
	}
	s.suspensions++
	s.mu.Unlock()
	return func() {
		s.m.recorder.stopSession(s)
		if endedHandoffID != "" {
			s.reportHandoffEnded(endedHandoffID)
		}
		disconnectCDP()
		held.release()
		s.mu.Lock()
		s.suspensions--
		s.mu.Unlock()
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
	endedHandoffID := s.endHandoffLocked()
	closeCDP := s.detachCDPLocked(cdpReasonTabClosed)
	s.mu.Unlock()
	s.m.recorder.stopSession(s)
	if endedHandoffID != "" {
		s.reportHandoffEnded(endedHandoffID)
	}
	closeCDP()
	s.closeViewers()
	held.releaseAt(deadline)
	s.changed()
}

// openResources are what an open session holds and its suspension or close
// releases.
type openResources struct {
	m                   *Manager
	stopPages           []func()
	unfinishedDownloads []string
	proc                *browserProcess
	contextID           cdp.BrowserContextID
	proxy               *EgressProxy
	route               *sessionRoute
	profileSlot         *profileProcessSlot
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
	if s.reopenCancel != nil {
		s.reopenCancel()
		s.reopenCancel = nil
	}
	held := openResources{m: s.m, proc: s.proc, contextID: s.contextID, proxy: s.proxy, route: s.route, windowHold: s.windowHold, profileSlot: s.profileSlot}
	if s.key.ProfileID != "" {
		s.clearProfileGrantLocked()
		s.profileSessionID = ""
		s.profileSlot = nil
		if s.controller != leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
			s.controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
			s.controllerRevision++
			if s.agentCancel != nil {
				s.agentCancel(errUserTookControl)
			}
		}
	}
	for _, page := range s.allPagesSortedLocked() {
		held.stopPages = append(held.stopPages, page.retireLocked())
	}
	s.popup = nil
	s.clearPickerLocked()
	s.pickerControl = nil
	held.unfinishedDownloads = s.dropUnfinishedDownloadsLocked()
	s.pages = map[string]*Page{}
	s.pageOpenings = nil
	s.openingLoss = nil
	s.setActivePageLocked("")
	s.proc = nil
	s.contextID = ""
	s.proxy = nil
	s.route = nil
	s.shownPage = nil
	s.windowHold = nil
	s.reopened = nil
	s.routeError = nil
	s.clearReopenStatusLocked()
	return held
}

// release stops the pages, disposes their browser context, and closes the proxy and route.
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
	for _, path := range h.unfinishedDownloads {
		removeUnfinishedDownload(path)
	}
	if h.profileSlot != nil {
		h.m.releaseProfileProcess(h.profileSlot, deadline)
	} else if remaining := deadline.Sub(h.m.clock.Now()); h.proc != nil && h.contextID != "" && remaining > 0 {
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
	if s.closed || (s.proc != proc && waitingFor == nil) || s.key.ProfileID == "" && (contextID == "" || contextID != info.BrowserContextID) {
		s.mu.Unlock()
		return
	}
	if s.pageByTargetLocked(info.TargetID) != nil {
		s.mu.Unlock()
		return
	}
	for opening := range s.pageOpenings {
		if opening.target == info.TargetID {
			s.mu.Unlock()
			return
		}
	}
	if len(s.pages)+len(s.pageOpenings) >= MaxPages {
		opener := s.pageByTargetLocked(info.OpenerID)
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
	opening.browserTargetURL = info.URL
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
		if p == nil {
			s.discardPage(opening, nil)
			slog.Debug("browser: adopt a popup", "tab_id", s.tabID, "error", err)
			return
		}
		s.mu.Lock()
		inPages := s.pages[p.id] == p
		var (
			visible      bool
			reopen       *reopenPlan
			finishRetire func()
		)
		if inPages {
			visible = s.pageVisibleLocked(p)
			delete(s.pages, p.id)
			finishRetire = p.retireLocked()
			reopen = s.endInitializingPopupLocked(p, pageClosed)
		}
		s.mu.Unlock()
		if inPages {
			finishRetire()
			s.closePageTarget(p.proc, p.targetID)
			if reopen != nil {
				go s.reopenLastPage(reopen)
			}
			if visible {
				s.changed()
			}
		} else {
			s.discardPage(opening, p)
		}
		slog.Debug("browser: adopt a popup", "tab_id", s.tabID, "error", err)
		return
	}
	_ = s.syncPageGuard(p)
	p.syncWorldModes()
	p.scheduleTitleRefresh()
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
	for opening := range s.pageOpenings {
		if opening.proc != proc {
			continue
		}
		switch opening.target {
		case targetID:
			opening.ended, opening.end = true, end
		case "":
			if opening.earlyEnds == nil {
				opening.earlyEnds = make(map[target.ID]pageEnd)
			}
			opening.earlyEnds[targetID] = end
		}
	}
	gone := s.pageByTargetLocked(targetID)
	if gone != nil && gone.proc != proc {
		gone = nil
	}
	if gone == nil {
		s.mu.Unlock()
		return
	}
	if gone.preparing {
		wasVisible := s.pageVisibleLocked(gone)
		finishRetirement := gone.retireLocked()
		delete(s.pages, gone.id)
		reopen := s.endInitializingPopupLocked(gone, end)
		s.mu.Unlock()
		finishRetirement()
		if end == pageCrashed {
			go s.closePageTarget(gone.proc, gone.targetID)
		}
		if reopen != nil {
			go s.reopenLastPage(reopen)
		}
		if wasVisible || reopen != nil {
			s.changed()
		}
		return
	}
	releaseHold, publish := s.removePageLocked(gone)
	var reopen *reopenPlan
	if s.readyPageCountLocked() == 0 && s.opening != nil {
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
	if s.picker != nil && s.picker.page == p {
		s.clearPickerLocked()
	}
	s.selectAfterPageEndsLocked(p)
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
	if pages := s.readyPagesLocked(); len(pages) > 0 {
		s.setActivePageLocked(pages[0].id)
		return
	}
	var next *Page
	for _, candidate := range s.pages {
		if s.pageVisibleLocked(candidate) && (next == nil || candidate.number < next.number) {
			next = candidate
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
	s.reopenCancel = nil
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
	ctx       context.Context
	cancel    context.CancelFunc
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
	if s.readyPageCountLocked() > 0 || s.selectablePageLocked(s.active) != nil || s.closed || s.proc == nil || s.opening != nil {
		return nil
	}
	reason := end.endText(gone.proc.windowed)
	if reopenedBeforeLoad {
		s.reopenStatus = reason + " again before it loaded, so the tab did not open it again. Open a page from the Pages menu, or with `leapmux browser page new`."
		return nil
	}
	reopenCtx, reopenCancel := context.WithCancel(s.m.ctx)
	plan := &reopenPlan{
		proc:      s.proc,
		contextID: s.contextID,
		url:       s.url,
		reason:    reason,
		slot:      s.reservePageLocked(s.proc),
		ctx:       reopenCtx,
		cancel:    reopenCancel,
	}
	s.opening = make(chan struct{})
	s.reopenCancel = reopenCancel
	s.status = leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_STARTING
	return plan
}

// reopenLastPage opens a page at the stored URL for a session whose last page
// went away, so the tab keeps a page to show and to act on. EnsureOpen waits
// for it. In a windowed browser, the page opens with its window hidden. A
// suspension or a close of the session during the reopen wins: the page that
// the reopen opened then goes away with the browser context.
func (s *Session) reopenLastPage(plan *reopenPlan) {
	defer plan.cancel()
	ctx, cancel := context.WithTimeout(plan.ctx, defaultStartTimeout)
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
	var refreshTitle bool
	if err == nil {
		err = s.publishPageLocked(plan.slot, p)
		if err == nil {
			refreshTitle = p.hasLoadedTitleStageLocked()
		}
	}
	if err != nil {
		slog.Warn("browser: open the last page of a browser tab again", "tab_id", s.tabID, "error", err)
		s.reopenStatus = fmt.Sprintf("%s, and the tab could not open it again: %v. Open a page from the Pages menu, or with `leapmux browser page new`.", plan.reason, err)
	} else {
		if s.active == "" {
			s.setActivePageLocked(p.id)
		}
		// A page at about:blank loads nothing more; any other page counts
		// as reopened until it loads.
		if plan.url != AboutBlank && !p.lifecycle["load"] {
			s.reopened = p
		}
		s.reopenStatus = plan.reason + ", so the tab opened it again."
	}
	s.mu.Unlock()
	if err == nil {
		if refreshTitle {
			p.scheduleTitleRefresh()
		}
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
	s.reopenStatus = ""
}

// onTargetInfoChanged stores metadata for a page that is opening or updates a
// published page. A published page reads its history again on a new browser
// URL because the renderer's first history read can precede the commit. If a
// provisional commit-time Target.targetInfoChanged arrives after the renderer
// already reached DOMContentLoaded/load/networkIdle, re-read Target.getTargetInfo
// so the provisional hostname title cannot overwrite or cancel the document title.
func (s *Session) onTargetInfoChanged(proc *browserProcess, info *target.Info) {
	s.mu.Lock()
	refreshHistory, refreshTitle, changed := s.updateTargetInfoLocked(proc, info, true)
	s.mu.Unlock()
	s.finishTargetInfoUpdate(refreshHistory, refreshTitle, changed)
}

// updateTargetInfoLocked applies target metadata from a Target.targetInfoChanged
// event (fromEvent=true) or a Target.getTargetInfo poll (fromEvent=false).
// Target.getTargetInfo reads Chromium's WebContents::GetVisibleURL(), which can
// return a pending navigation's URL before NavigationController commits it; only
// Target.targetInfoChanged updates p.url, browserTargetURL, and history refreshes.
func (s *Session) updateTargetInfoLocked(proc *browserProcess, info *target.Info, fromEvent bool) (refreshHistory, refreshTitle *Page, changed bool) {
	for opening := range s.pageOpenings {
		if opening.proc == proc && opening.target == info.TargetID {
			opening.metadataRevision++
			opening.targetInfo = info
			if fromEvent {
				opening.browserTargetURL = info.URL
			}
			return nil, nil, false
		}
	}
	if p := s.pageByTargetLocked(info.TargetID); p != nil && p.proc == proc {
		p.metadataRevision++
		title := stripNUL(info.Title)
		changed = p.title != title
		p.title = title
		if fromEvent && p.url != info.URL {
			changed = true
			p.url = info.URL
		}
		if p.preparing {
			if fromEvent {
				p.browserTargetURL = info.URL
			}
			if !s.pageVisibleLocked(p) {
				changed = false
			}
			return nil, nil, changed
		}
		if fromEvent && p.browserTargetURL != info.URL {
			p.browserTargetURL = info.URL
			refreshHistory = p
		}
		if fromEvent && p.hasLoadedTitleStageLocked() {
			refreshTitle = p
		}
	}
	return refreshHistory, refreshTitle, changed
}

func (s *Session) finishTargetInfoUpdate(refreshHistory, refreshTitle *Page, changed bool) {
	if refreshHistory != nil {
		refreshHistory.scheduleHistoryRefresh()
	}
	if refreshTitle != nil {
		refreshTitle.scheduleTitleRefresh()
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

// Navigate loads url in a page, the active page for an empty id.
func (s *Session) Navigate(ctx context.Context, pageID, url string) error {
	p, err := s.page(pageID)
	if err != nil {
		return err
	}
	return p.navigate(ctx, url)
}

// SetController explicitly sets who drives the tab. Taking control cancels the
// agent's action and closes the CDP endpoint. Handing back disables the picker
// and clears the handoff request. Either transition clears the picker's claim
// to control and updates the window's input guard before publishing the change.
func (s *Session) SetController(controller leapmuxv1.BrowserController) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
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
	if s.key.ProfileID != "" && s.profileGrant.ctx == nil {
		controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER
	}
	previous := s.controller
	s.controller = controller
	if previous != controller {
		s.controllerRevision++
	}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER && s.agentCancel != nil {
		// The agent's action in flight fails with "the user took control",
		// before the new controller is published.
		s.agentCancel(errUserTookControl)
	}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		s.clearProfileGrantLocked()
	}
	endedHandoffID := ""
	closeCDP := func() {}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		// Wake any showWindowLocked waiting for an agent input lift to end.
		for _, p := range s.pages {
			if p.inputLiftsDone != nil {
				close(p.inputLiftsDone)
				p.inputLiftsDone = nil
			}
		}
		// Disconnect automation clients before user control takes effect.
		closeCDP = s.detachCDPLocked(cdpReasonUserTookControl)
	} else {
		// A popup is the user's: it closes when the agents take over, and
		// the hand-back answers the agent's hand-off.
		s.popup = nil
		endedHandoffID = s.endHandoffLocked()
	}
	return func() {
		if endedHandoffID != "" {
			s.reportHandoffEnded(endedHandoffID)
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
