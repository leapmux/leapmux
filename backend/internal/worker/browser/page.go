package browser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	cdpbrowser "github.com/chromedp/cdproto/browser"
	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	cdplog "github.com/chromedp/cdproto/log"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/overlay"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// consoleRingSize and networkRingSize cap the rings of one page; the
	// oldest entry leaves first.
	consoleRingSize = 500
	networkRingSize = 1000
	// pageCallTimeout limits one CDP call that a page's own bookkeeping makes.
	pageCallTimeout = 10 * time.Second
)

// Page is one page of a session: a Chromium page target in the session's
// browser context, attached over a flat session.
type Page struct {
	s         *Session
	proc      *browserProcess
	number    int
	id        string
	targetID  target.ID
	sessionID string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	events *cdpconn.EventStream

	// The fields below are guarded by the session's mutex.
	url          string
	committedURL string
	title        string
	loading      bool
	canGoBack    bool
	canGoForward bool
	mainFrameID  cdp.FrameID
	// browserTargetURL is the last URL from the browser's Target domain.
	// The renderer can update url before the browser commits its history.
	browserTargetURL string
	// metadataRevision changes when a target update arrives or a title read
	// starts. A later update or read supersedes earlier reads.
	metadataRevision uint64
	// navigations counts the main frame's committed navigations.
	navigations uint64
	// worlds are LeapMux's isolated worlds in the page's documents.
	worlds    map[worldKey]*world
	frames    map[cdp.FrameID]cdp.LoaderID
	lifecycle map[string]bool
	dialog    *leapmuxv1.BrowserDialog
	// dialogSignal is closed while a JavaScript dialog is open, which ends
	// every page call in flight.
	dialogSignal chan struct{}
	console      *ring[*leapmuxv1.BrowserConsoleEntry]
	network      *ring[*networkEntry]
	requests     map[network.RequestID]*networkEntry
	children     map[string]*childTarget
	stopped      bool

	// chooser is the file chooser that the page opened and that waits for the
	// user's files; nil when none is open (downloads.go).
	chooser *fileChooser

	// The page's window in a windowed browser (window.go): its id, 0 while
	// unknown; the bounds that it had when it was last hidden, nil before
	// the first hide; whether a keep-alive screencast runs on the page;
	// whether the page ignores input; and how many agent inputs lift that
	// flag now.
	windowID      cdpbrowser.WindowID
	windowBounds  *cdpbrowser.Bounds
	keepAlive     bool
	ignoringInput bool
	inputLifts    int

	// historyReads serializes the reads of the page's history; see
	// scheduleHistoryRefresh.
	historyReads historyRefresher
}

// historyRefresher runs one read of a page's history at a time, and runs
// another after it when a navigation asked for one meanwhile. Reads that ran
// side by side could finish out of order and leave the flags of an earlier
// read. Its own mutex guards it, so a navigation event never waits on the
// session's lock to ask.
type historyRefresher struct {
	mu      sync.Mutex
	dirty   bool
	running bool
}

// cdpStep is one call of a fixed sequence of calls.
type cdpStep struct {
	method string
	params any
}

// childTarget is an out-of-process iframe or a dedicated worker of a page,
// auto-attached to the page's session.
type childTarget struct {
	sessionID string
	targetID  target.ID
	kind      string
	events    *cdpconn.EventStream
	cancel    context.CancelFunc
}

// networkEntry is one request of a page.
type networkEntry struct {
	entry *leapmuxv1.BrowserNetworkEntry
	// sessionID is the CDP session that saw the request: the page's, or a
	// child's. Its bodies are read on that session.
	sessionID       string
	requestHeaders  map[string]string
	responseHeaders map[string]string
	hasPostData     bool
	// withheld is true for a request that the page sent while the user
	// controlled the tab, or just after a hand-back: an agent reads no body
	// and no header value of it.
	withheld bool
	started  float64
	finished bool
}

func newPage(s *Session, proc *browserProcess, number int, targetID target.ID, sessionID string) *Page {
	ctx, cancel := context.WithCancel(s.m.ctx)
	p := &Page{
		s:         s,
		proc:      proc,
		number:    number,
		id:        pageID(number),
		targetID:  targetID,
		sessionID: sessionID,
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
		url:       AboutBlank,
		frames:    map[cdp.FrameID]cdp.LoaderID{},
		lifecycle: map[string]bool{},
		console:   newRing[*leapmuxv1.BrowserConsoleEntry](consoleRingSize),
		network:   newRing[*networkEntry](networkRingSize),
		requests:  map[network.RequestID]*networkEntry{},
		children:  map[string]*childTarget{},
		worlds:    map[worldKey]*world{},

		browserTargetURL: AboutBlank,
		dialogSignal:     make(chan struct{}),
	}
	// A request that leaves the ring leaves the index too, so the index of a
	// long-lived page stays as small as its ring. The ring adds under the
	// session's mutex, which guards requests.
	p.network.evict = func(n *networkEntry) {
		id := network.RequestID(n.entry.GetRequestId())
		if p.requests[id] == n {
			delete(p.requests, id)
		}
	}
	return p
}

// ID is the page's id within its session, such as "p1".
func (p *Page) ID() string { return p.id }

// errDialogOpen is the error of a page call that a JavaScript dialog left
// unanswered: a dialog blocks the page's main thread, so Chromium answers
// nothing that needs the page until the dialog closes.
var errDialogOpen = &RefusedError{Message: "a JavaScript dialog is open on the page; answer it with `leapmux browser dialog accept` or `leapmux browser dialog dismiss`"}

func (p *Page) call(ctx context.Context, method string, params, result any) error {
	return p.callOn(ctx, p.sessionID, method, params, result)
}

// callOn calls a method on one of the page's CDP sessions: its own, or a
// child target's. It fails at once with errDialogOpen while a JavaScript
// dialog is open, or when one opens before the answer: a call that waits on
// the page never hangs behind a dialog.
func (p *Page) callOn(ctx context.Context, sessionID, method string, params, result any) error {
	p.s.mu.Lock()
	signal := p.dialogSignal
	p.s.mu.Unlock()
	err := p.proc.conn.CallUntil(ctx, signal, sessionID, method, params, result)
	if errors.Is(err, cdpconn.ErrStopped) {
		return errDialogOpen
	}
	return err
}

// start enables what the session reads from the page and starts its event
// loop: the page's events, its child targets' events, the focus emulation
// that lets input work in a page that no viewer shows, and the viewport.
func (p *Page) start(ctx context.Context, viewport *leapmuxv1.BrowserViewport) error {
	return p.startWithCalls(ctx, viewport, p.call)
}

type pageCall func(context.Context, string, any, any) error

func (p *Page) startWithCalls(ctx context.Context, viewport *leapmuxv1.BrowserViewport, call pageCall) error {
	// Reserve the initial history read before the event loop can schedule a
	// newer one. Navigation events can request another read in the meantime.
	p.historyReads.mu.Lock()
	p.historyReads.running = true
	p.historyReads.mu.Unlock()
	defer p.continueHistoryRefresh()
	p.s.mu.Lock()
	if p.stopped {
		p.s.mu.Unlock()
		return context.Canceled
	}
	events := p.proc.conn.Subscribe(p.sessionID)
	p.events = events
	p.s.mu.Unlock()
	go p.loop(events)
	for _, step := range []cdpStep{
		{cdppage.CommandEnable, nil},
		{cdppage.CommandSetLifecycleEventsEnabled, &cdppage.SetLifecycleEventsEnabledParams{Enabled: true}},
		interceptFileChooserStep,
		{runtime.CommandEnable, nil},
		installSteps()[0],
		installSteps()[1],
		{network.CommandEnable, &network.EnableParams{}},
		{cdplog.CommandEnable, nil},
		{cdpdom.CommandEnable, &cdpdom.EnableParams{}},
		{emulation.CommandSetFocusEmulationEnabled, &emulation.SetFocusEmulationEnabledParams{Enabled: true}},
		{emulation.CommandSetDeviceMetricsOverride, deviceMetrics(viewport)},
		{target.CommandSetAutoAttach, &target.SetAutoAttachParams{AutoAttach: true, WaitForDebuggerOnStart: true, Flatten: ptr(true)}},
	} {
		if err := call(ctx, step.method, step.params, nil); err != nil {
			return fmt.Errorf("prepare a page (%s): %w", step.method, err)
		}
	}
	if err := p.readFrameTree(ctx, call); err != nil {
		return err
	}
	return p.readHistory(ctx, call)
}

// readFrameTree records the main frame and the frames that exist when the
// page starts. A page that something else opened, such as a popup, may have
// committed its document before its events were enabled, and no
// Page.frameNavigated reports that commit.
func (p *Page) readFrameTree(ctx context.Context, call pageCall) error {
	var tree cdppage.GetFrameTreeResult
	if err := call(ctx, cdppage.CommandGetFrameTree, nil, &tree); err != nil {
		return fmt.Errorf("prepare a page (%s): %w", cdppage.CommandGetFrameTree, err)
	}
	if tree.FrameTree == nil || tree.FrameTree.Frame == nil {
		return nil
	}
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	var walk func(t *cdppage.FrameTree)
	walk = func(t *cdppage.FrameTree) {
		if _, seen := p.frames[t.Frame.ID]; !seen {
			p.frames[t.Frame.ID] = t.Frame.LoaderID
		}
		for _, child := range t.ChildFrames {
			if child.Frame != nil {
				walk(child)
			}
		}
	}
	walk(tree.FrameTree)
	if p.mainFrameID == "" {
		main := tree.FrameTree.Frame
		p.mainFrameID = main.ID
		if url := main.URL + main.URLFragment; url != "" {
			p.url = url
			if url != AboutBlank {
				p.recordCommittedURLLocked(url)
			}
		}
	}
	return nil
}

func deviceMetrics(v *leapmuxv1.BrowserViewport) *emulation.SetDeviceMetricsOverrideParams {
	scale := v.GetDeviceScaleFactor()
	if scale <= 0 {
		scale = 1
	}
	return &emulation.SetDeviceMetricsOverrideParams{Width: int64(v.GetWidth()), Height: int64(v.GetHeight()), DeviceScaleFactor: scale, Mobile: false}
}

// stop ends the page's event loop and its child streams. It closes nothing in
// the browser: the session disposes its whole context, or the target already
// ended.
func (p *Page) stop() {
	p.s.mu.Lock()
	finish := p.retireLocked()
	p.s.mu.Unlock()
	finish()
}

// retireLocked marks the page retired before it leaves the session. It returns
// the work that stops the streams after the caller releases the session lock.
func (p *Page) retireLocked() func() {
	if p.stopped {
		return func() {}
	}
	p.stopped = true
	events, children := p.events, p.children
	p.children = nil
	return func() {
		p.s.refs.ForgetPage(p.id)
		p.cancel()
		if events != nil {
			events.Close()
		}
		for _, child := range children {
			child.events.Close()
		}
	}
}

// infoLocked is the page as BrowserState and the CLI list it.
func (p *Page) infoLocked() *leapmuxv1.BrowserPage {
	page := &leapmuxv1.BrowserPage{
		PageId:       p.id,
		Url:          p.url,
		Title:        p.title,
		Loading:      p.loading,
		CanGoBack:    p.canGoBack,
		CanGoForward: p.canGoForward,
	}
	if p.s.proxy != nil {
		page.LoopbackAddress = p.s.proxy.LoopbackAddress(p.url)
	}
	return page
}

// loop handles the page's events in order until the page stops.
func (p *Page) loop(events *cdpconn.EventStream) {
	defer close(p.done)
	defer events.Close()
	for {
		event, ok := events.Next(p.ctx)
		if !ok {
			return
		}
		p.handle(event)
	}
}

// childLoop handles the events of one child target.
func (p *Page) childLoop(child *childTarget) {
	defer child.events.Close()
	for {
		event, ok := child.events.Next(p.ctx)
		if !ok {
			return
		}
		p.handle(event)
	}
}

func (p *Page) handle(event cdpconn.Event) {
	switch event.Method {
	case "Page.frameNavigated":
		var ev cdppage.EventFrameNavigated
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.Frame != nil {
			p.frameNavigated(event.SessionID, ev.Frame, ev.Type == cdppage.NavigationTypeBackForwardCacheRestore)
		}
	case "Page.frameDetached":
		var ev cdppage.EventFrameDetached
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.frameDetached(ev.FrameID)
		}
	case "Page.lifecycleEvent":
		var ev cdppage.EventLifecycleEvent
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.lifecycleEvent(ev)
		}
	case "Page.loadEventFired":
		if event.SessionID == p.sessionID {
			p.setLoading(false)
		}
	case "Page.navigatedWithinDocument":
		var ev cdppage.EventNavigatedWithinDocument
		if event.SessionID == p.sessionID && cdpconn.DecodeEvent(event, &ev) == nil {
			p.navigatedWithinDocument(ev)
		}
	case "Page.javascriptDialogOpening":
		var ev cdppage.EventJavascriptDialogOpening
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.setDialog(&leapmuxv1.BrowserDialog{Kind: dialogKind(ev.Type), Message: ev.Message, DefaultPrompt: ev.DefaultPrompt})
		}
	case "Page.javascriptDialogClosed":
		p.setDialog(nil)
	case "Page.fileChooserOpened":
		var ev cdppage.EventFileChooserOpened
		if cdpconn.DecodeEvent(event, &ev) == nil {
			go p.onFileChooserOpened(event.SessionID, ev)
		}
	case "Runtime.executionContextCreated":
		var ev runtime.EventExecutionContextCreated
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.worldCreated(event.SessionID, ev)
		}
	case "Runtime.executionContextDestroyed":
		var ev runtime.EventExecutionContextDestroyed
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.worldDestroyed(event.SessionID, ev.ExecutionContextUniqueID)
		}
	case "Runtime.executionContextsCleared":
		p.worldsCleared(event.SessionID)
	case "Runtime.bindingCalled":
		var ev runtime.EventBindingCalled
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.onBindingCalled(event.SessionID, ev)
		}
	case "Overlay.inspectNodeRequested":
		var ev overlay.EventInspectNodeRequested
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.s.mu.Lock()
			picker := p.pickerForPageLocked()
			p.s.mu.Unlock()
			if picker != nil {
				go p.onInspectNode(picker, event.SessionID, ev.BackendNodeID)
			}
		}
	case "Page.screencastFrame":
		var ev cdppage.EventScreencastFrame
		if event.SessionID == p.sessionID && cdpconn.DecodeEvent(event, &ev) == nil {
			p.onScreencastFrame(&ev)
		}
	case "Runtime.consoleAPICalled":
		var ev runtime.EventConsoleAPICalled
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.consoleCalled(ev)
		}
	case "Runtime.exceptionThrown":
		var ev runtime.EventExceptionThrown
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.ExceptionDetails != nil {
			p.addConsole(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, exceptionText(ev.ExceptionDetails), ev.ExceptionDetails.URL, int32(ev.ExceptionDetails.LineNumber)+1)
		}
	case "Log.entryAdded":
		var ev cdplog.EventEntryAdded
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.Entry != nil {
			p.addConsole(logLevel(ev.Entry.Level), ev.Entry.Text, ev.Entry.URL, int32(ev.Entry.LineNumber)+1)
		}
	case "Network.requestWillBeSent":
		var ev network.EventRequestWillBeSent
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.Request != nil {
			p.requestWillBeSent(event.SessionID, ev)
		}
	case "Network.responseReceived":
		var ev network.EventResponseReceived
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.Response != nil {
			p.responseReceived(ev)
		}
	case "Network.loadingFinished":
		var ev network.EventLoadingFinished
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.loadingFinished(ev)
		}
	case "Network.loadingFailed":
		var ev network.EventLoadingFailed
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.loadingFailed(ev)
		}
	case "Target.attachedToTarget":
		var ev target.EventAttachedToTarget
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.TargetInfo != nil {
			p.attachChild(ev)
		}
	case "Target.detachedFromTarget":
		var ev target.EventDetachedFromTarget
		if cdpconn.DecodeEvent(event, &ev) == nil {
			p.detachChild(string(ev.SessionID))
		}
	}
}

// frameNavigated records a committed navigation of a frame. Only the page's
// own session reports its main frame: an out-of-process iframe's session
// reports the iframe's frame.
//
// A document that the back-forward cache restores is loaded already:
// Chromium sends it no lifecycle events, so the commit marks it loaded.
func (p *Page) frameNavigated(sessionID string, frame *cdp.Frame, restored bool) {
	p.s.mu.Lock()
	if p.stopped {
		p.s.mu.Unlock()
		return
	}
	previousLoader := p.frames[frame.ID]
	p.frames[frame.ID] = frame.LoaderID
	main := frame.ParentID == "" && sessionID == p.sessionID
	popupClosed := p.clearSelectPopupForFrameLocked(frame.ID)
	if main {
		p.mainFrameID = frame.ID
		p.navigations++
		p.recordCommittedURLLocked(frame.URL + frame.URLFragment)
		p.s.navigatedSinceHandBack = true
		p.setDialogLocked(nil)
		p.chooser = nil
		p.clearSelectPopupLocked(nil)
		p.lifecycle = map[string]bool{}
		p.loading = !restored
		if restored {
			for _, stage := range []string{"DOMContentLoaded", "load", "networkIdle"} {
				p.lifecycle[stage] = true
			}
		}
	}
	var picker *pickerActivation
	if main || (previousLoader != "" && previousLoader != frame.LoaderID) {
		if active := p.s.picker; active != nil && active.page == p {
			picker = p.s.clearPickerLocked()
		}
	}
	if main {
		p.s.sourceMaps.reset()
	}
	p.s.refs.FrameNavigated(frame.ID, frame.LoaderID)
	p.s.mu.Unlock()
	p.s.finishPickerAsync(picker)
	if main {
		p.scheduleHistoryRefresh()
	}
	if main || popupClosed {
		p.s.changed()
	}
}

// navigatedWithinDocument records a main-frame history or fragment change.
// The page keeps its document state and the user's hand-back privacy window.
func (p *Page) navigatedWithinDocument(event cdppage.EventNavigatedWithinDocument) {
	p.s.mu.Lock()
	if p.stopped || event.FrameID == "" || event.FrameID != p.mainFrameID {
		p.s.mu.Unlock()
		return
	}
	p.recordCommittedURLLocked(event.URL)
	p.s.mu.Unlock()
	p.scheduleHistoryRefresh()
	go p.refreshTitle()
	p.s.changed()
}

// recordCommittedURLLocked records the page's committed URL. The session
// remembers the active page's last allowed location for its next open.
func (p *Page) recordCommittedURLLocked(url string) {
	p.url = url
	active := p.s.active == p.id && p.s.pages[p.id] == p
	if URLAllowed(url) == nil {
		p.committedURL = url
		if active {
			p.s.url = url
		}
	}
	if active && p.s.reopened == nil {
		p.s.clearReopenStatusLocked()
	}
}

// frameDetached forgets a frame that left the page, and makes its refs stale.
func (p *Page) frameDetached(frameID cdp.FrameID) {
	p.s.mu.Lock()
	if p.stopped {
		p.s.mu.Unlock()
		return
	}
	delete(p.frames, frameID)
	p.s.refs.FrameDetached(frameID)
	popupClosed := p.clearSelectPopupForFrameLocked(frameID)
	p.s.mu.Unlock()
	if popupClosed {
		p.s.changed()
	}
}

func (p *Page) lifecycleEvent(ev cdppage.EventLifecycleEvent) {
	p.s.mu.Lock()
	if p.stopped || (ev.FrameID != p.mainFrameID && p.mainFrameID != "") {
		p.s.mu.Unlock()
		return
	}
	if ev.Name == "init" {
		p.lifecycle = map[string]bool{}
		p.loading = true
	}
	p.lifecycle[ev.Name] = true
	if ev.Name == "load" {
		p.loading = false
		if p.s.reopened == p {
			// The reopened page loaded: when it goes away later, the session
			// opens it again (reopenLastPage).
			p.s.reopened = nil
		}
	}
	p.s.mu.Unlock()
	switch ev.Name {
	case "DOMContentLoaded", "load", "networkIdle":
		// Chromium reports a URL change through Target.targetInfoChanged, but
		// not a <title> that the document sets, so the page reads its title at
		// each stage of the load.
		go p.refreshTitle()
	}
	p.s.changed()
}

// refreshTitle reads the title and URL of the page's target. An update or
// read that starts later can supersede this read before its reply arrives.
func (p *Page) refreshTitle() {
	p.s.mu.Lock()
	revision := p.currentMetadataRevisionLocked()
	if revision == nil {
		p.s.mu.Unlock()
		return
	}
	(*revision)++
	readRevision := *revision
	p.s.mu.Unlock()

	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	defer cancel()
	var info target.GetTargetInfoResult
	if err := p.proc.conn.Call(ctx, "", target.CommandGetTargetInfo, &target.GetTargetInfoParams{TargetID: p.targetID}, &info); err != nil || info.TargetInfo == nil || info.TargetInfo.TargetID != p.targetID {
		return
	}
	p.s.mu.Lock()
	revision = p.currentMetadataRevisionLocked()
	if revision == nil || *revision != readRevision {
		p.s.mu.Unlock()
		return
	}
	refreshHistory, changed := p.s.updateTargetInfoLocked(p.proc, info.TargetInfo)
	p.s.mu.Unlock()
	p.s.finishTargetInfoUpdate(refreshHistory, changed)
}

// currentMetadataRevisionLocked finds the revision while the page is opening
// or published. Publishing carries the opening's revision to the page.
func (p *Page) currentMetadataRevisionLocked() *uint64 {
	if p.stopped {
		return nil
	}
	if p.s.pages[p.id] == p {
		return &p.metadataRevision
	}
	for opening := range p.s.pageOpenings {
		if opening.proc == p.proc && opening.target == p.targetID {
			return &opening.metadataRevision
		}
	}
	return nil
}

func (p *Page) setLoading(loading bool) {
	p.s.mu.Lock()
	changed := p.loading != loading
	p.loading = loading
	p.s.mu.Unlock()
	if changed {
		p.s.changed()
	}
}

// setDialog records the page's open dialog, or none.
func (p *Page) setDialog(dialog *leapmuxv1.BrowserDialog) {
	p.s.mu.Lock()
	p.setDialogLocked(dialog)
	p.s.mu.Unlock()
	p.s.changed()
}

// setDialogLocked records the page's dialog. While one is open,
// dialogSignal is closed, which ends every page call in flight.
func (p *Page) setDialogLocked(dialog *leapmuxv1.BrowserDialog) {
	switch {
	case dialog != nil && p.dialog == nil:
		close(p.dialogSignal)
	case dialog == nil && p.dialog != nil:
		p.dialogSignal = make(chan struct{})
	}
	p.dialog = dialog
}

// Dialog is the open JavaScript dialog of the page, or nil.
func (p *Page) Dialog() *leapmuxv1.BrowserDialog {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if p.dialog == nil {
		return nil
	}
	return cloneDialog(p.dialog)
}

func dialogKind(t cdppage.DialogType) leapmuxv1.BrowserDialogKind {
	switch t {
	case cdppage.DialogTypeAlert:
		return leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT
	case cdppage.DialogTypeConfirm:
		return leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM
	case cdppage.DialogTypePrompt:
		return leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_PROMPT
	case cdppage.DialogTypeBeforeunload:
		return leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_BEFORE_UNLOAD
	default:
		return leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_UNSPECIFIED
	}
}

// scheduleHistoryRefresh asks for a read of whether the page can go back and
// forward. The renderer can report a navigation before the browser commits
// its history entry, so the page asks at frameNavigated and again when the
// browser reports the target's new URL (Session.onTargetInfoChanged), and the
// last read follows the last ask.
func (p *Page) scheduleHistoryRefresh() {
	h := &p.historyReads
	h.mu.Lock()
	h.dirty = true
	if h.running {
		h.mu.Unlock()
		return
	}
	h.running = true
	h.mu.Unlock()
	go p.runHistoryRefresh()
}

func (p *Page) continueHistoryRefresh() {
	h := &p.historyReads
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dirty {
		go p.runHistoryRefresh()
	} else {
		h.running = false
	}
}

// runHistoryRefresh reads the history until no ask is left.
func (p *Page) runHistoryRefresh() {
	h := &p.historyReads
	for {
		h.mu.Lock()
		if !h.dirty {
			h.running = false
			h.mu.Unlock()
			return
		}
		h.dirty = false
		h.mu.Unlock()
		ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
		err := p.refreshHistory(ctx)
		cancel()
		if err == nil {
			p.s.changed()
		}
	}
}

// refreshHistory reads whether the page can go back and forward.
func (p *Page) refreshHistory(ctx context.Context) error {
	return p.readHistory(ctx, p.call)
}

func (p *Page) readHistory(ctx context.Context, call pageCall) error {
	var history cdppage.GetNavigationHistoryResult
	if err := call(ctx, cdppage.CommandGetNavigationHistory, nil, &history); err != nil {
		return err
	}
	p.s.mu.Lock()
	p.canGoBack = history.CurrentIndex > 0
	p.canGoForward = history.CurrentIndex+1 < int64(len(history.Entries))
	p.s.mu.Unlock()
	return nil
}

// navigate loads url in the page.
func (p *Page) navigate(ctx context.Context, url string) error {
	if err := URLAllowed(url); err != nil {
		return err
	}
	var result cdppage.NavigateResult
	if err := p.call(ctx, cdppage.CommandNavigate, &cdppage.NavigateParams{URL: url}, &result); err != nil {
		return err
	}
	if result.ErrorText != "" {
		return fmt.Errorf("%s did not load: %s", url, result.ErrorText)
	}
	return nil
}

func (p *Page) consoleCalled(ev runtime.EventConsoleAPICalled) {
	var parts []string
	for _, arg := range ev.Args {
		parts = append(parts, remoteObjectText(arg))
	}
	url, line := "", int32(0)
	if ev.StackTrace != nil && len(ev.StackTrace.CallFrames) > 0 {
		url = ev.StackTrace.CallFrames[0].URL
		line = int32(ev.StackTrace.CallFrames[0].LineNumber) + 1
	}
	p.addConsole(consoleLevel(ev.Type), strings.Join(parts, " "), url, line)
}

func remoteObjectText(arg *runtime.RemoteObject) string {
	if arg == nil {
		return ""
	}
	if len(arg.Value) > 0 {
		text := string(arg.Value)
		if strings.HasPrefix(text, `"`) && strings.HasSuffix(text, `"`) && len(text) >= 2 {
			var s string
			if cdpconn.DecodeEvent(cdpconn.Event{Params: arg.Value}, &s) == nil {
				return s
			}
		}
		return text
	}
	if arg.UnserializableValue != "" {
		return string(arg.UnserializableValue)
	}
	if arg.Description != "" {
		return arg.Description
	}
	return string(arg.Type)
}

func exceptionText(details *runtime.ExceptionDetails) string {
	if details.Exception != nil && details.Exception.Description != "" {
		return details.Exception.Description
	}
	return details.Text
}

func consoleLevel(t runtime.ConsoleAPICalledType) leapmuxv1.BrowserConsoleLevel {
	switch t {
	case runtime.ConsoleAPICalledTypeError, runtime.ConsoleAPICalledTypeAssert:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR
	case runtime.ConsoleAPICalledTypeWarning:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING
	case runtime.ConsoleAPICalledTypeDebug, runtime.ConsoleAPICalledTypeTrace:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG
	default:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO
	}
}

func logLevel(level cdplog.EntryLevel) leapmuxv1.BrowserConsoleLevel {
	switch level {
	case cdplog.EntryLevelError:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR
	case cdplog.EntryLevelWarning:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING
	case cdplog.EntryLevelVerbose:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG
	default:
		return leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO
	}
}

func (p *Page) addConsole(level leapmuxv1.BrowserConsoleLevel, text, url string, line int32) {
	p.s.mu.Lock()
	entry := &leapmuxv1.BrowserConsoleEntry{Level: level, Text: text, Url: url, Line: line, TimeUnixMs: p.s.m.clock.Now().UnixMilli()}
	entry.Seq = p.console.add(entry)
	p.s.mu.Unlock()
}

// logError adds an error entry of LeapMux's own to the page's console ring.
func (p *Page) logError(text string) {
	p.addConsole(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR, text, "", 0)
}

func (p *Page) requestWillBeSent(sessionID string, ev network.EventRequestWillBeSent) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	if existing := p.requests[ev.RequestID]; existing != nil && ev.RedirectResponse != nil {
		// A redirect ends the previous hop under the same id.
		existing.entry.Status = int32(ev.RedirectResponse.Status)
		existing.finished = true
	}
	entry := &networkEntry{
		entry: &leapmuxv1.BrowserNetworkEntry{
			RequestId:    string(ev.RequestID),
			Method:       ev.Request.Method,
			Url:          ev.Request.URL + ev.Request.URLFragment,
			ResourceType: string(ev.Type),
			StartUnixMs:  int64(float64(ev.WallTime) * 1000),
		},
		sessionID:      sessionID,
		requestHeaders: headerMap(ev.Request.Headers),
		hasPostData:    ev.Request.HasPostData,
		withheld:       p.s.withheldLocked(),
		started:        float64(ev.Timestamp),
	}
	p.requests[ev.RequestID] = entry
	p.network.add(entry)
}

func headerMap(headers network.Headers) map[string]string {
	out := map[string]string{}
	for name, value := range headers {
		out[name] = fmt.Sprint(value)
	}
	return out
}

func (p *Page) responseReceived(ev network.EventResponseReceived) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	entry := p.requests[ev.RequestID]
	if entry == nil {
		return
	}
	entry.entry.Status = int32(ev.Response.Status)
	entry.responseHeaders = headerMap(ev.Response.Headers)
}

func (p *Page) loadingFinished(ev network.EventLoadingFinished) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	entry := p.requests[ev.RequestID]
	if entry == nil {
		return
	}
	entry.entry.EncodedBytes = int64(ev.EncodedDataLength)
	entry.entry.DurationMs = int64((float64(ev.Timestamp) - entry.started) * 1000)
	entry.finished = true
}

func (p *Page) loadingFailed(ev network.EventLoadingFailed) {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	entry := p.requests[ev.RequestID]
	if entry == nil {
		return
	}
	entry.entry.Failure = ev.ErrorText
	if ev.Canceled && entry.entry.Failure == "" {
		entry.entry.Failure = "canceled"
	}
	entry.entry.DurationMs = int64((float64(ev.Timestamp) - entry.started) * 1000)
	entry.finished = true
}

// attachChild enables what the session reads from an auto-attached child
// target (an out-of-process iframe or a dedicated worker), then lets it run.
func (p *Page) attachChild(ev target.EventAttachedToTarget) {
	sessionID := string(ev.SessionID)
	p.s.mu.Lock()
	if p.stopped || p.children[sessionID] != nil {
		p.s.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(p.ctx)
	child := &childTarget{
		sessionID: sessionID,
		targetID:  ev.TargetInfo.TargetID,
		kind:      ev.TargetInfo.Type,
		events:    p.proc.conn.Subscribe(sessionID),
		cancel:    cancel,
	}
	p.children[sessionID] = child
	p.s.mu.Unlock()
	go p.childLoop(child)
	go p.prepareChild(ctx, child, ev.WaitingForDebugger)
}

func (p *Page) prepareChild(ctx context.Context, child *childTarget, waitingForDebugger bool) {
	setupCtx, cancel := context.WithTimeout(ctx, pageCallTimeout)
	defer cancel()
	sessionID := child.sessionID
	// Every call is written before any answer is read: a child that waits for
	// its debugger answers Runtime.enable only after the resume, so waiting
	// for each answer in turn would leave it paused for good (a service
	// worker's registration would never settle). The browser processes one
	// session's calls in order, so the enables still precede the resume.
	steps := []cdpStep{
		{runtime.CommandEnable, nil},
		{network.CommandEnable, &network.EnableParams{}},
	}
	if child.kind == "iframe" {
		steps = append(steps, installSteps()...)
		steps = append(steps,
			cdpStep{cdppage.CommandEnable, nil},
			cdpStep{cdppage.CommandSetLifecycleEventsEnabled, &cdppage.SetLifecycleEventsEnabledParams{Enabled: true}},
			interceptFileChooserStep,
			cdpStep{cdplog.CommandEnable, nil},
			cdpStep{cdpdom.CommandEnable, &cdpdom.EnableParams{}},
			cdpStep{target.CommandSetAutoAttach, &target.SetAutoAttachParams{AutoAttach: true, WaitForDebuggerOnStart: true, Flatten: ptr(true)}},
		)
	}
	pending := make([]*cdpconn.Pending, 0, len(steps))
	for _, step := range steps {
		call, err := p.proc.conn.StartContext(setupCtx, sessionID, step.method, step.params)
		if err != nil {
			slog.Debug("browser: prepare a child target", "method", step.method, "kind", child.kind, "error", err)
			break
		}
		pending = append(pending, call)
	}
	if waitingForDebugger {
		p.resumeChild(ctx, child)
	}
	for i, call := range pending {
		if err := call.Wait(setupCtx, nil); err != nil {
			slog.Debug("browser: prepare a child target", "method", steps[i].method, "kind", child.kind, "error", err)
		}
	}
	if child.kind == "iframe" {
		p.s.mu.Lock()
		picker := p.pickerForPageLocked()
		p.s.mu.Unlock()
		if picker != nil {
			go p.inspectAttachedChild(picker, sessionID)
		}
	}
}

// resumeChild gives a paused target a fresh deadline even if its setup timed
// out while queueing a command. A child whose resume fails can be detached.
func (p *Page) resumeChild(ctx context.Context, child *childTarget) {
	resumeCtx, cancel := context.WithTimeout(ctx, pageCallTimeout)
	err := p.proc.conn.Call(resumeCtx, child.sessionID, runtime.CommandRunIfWaitingForDebugger, nil, nil)
	cancel()
	if err == nil || ctx.Err() != nil {
		return
	}
	slog.Debug("browser: resume a child target", "kind", child.kind, "error", err)
	detachCtx, cancel := context.WithTimeout(ctx, pageCallTimeout)
	err = p.proc.conn.Call(detachCtx, "", target.CommandDetachFromTarget, &target.DetachFromTargetParams{SessionID: target.SessionID(child.sessionID)}, nil)
	cancel()
	if err == nil {
		p.detachChild(child.sessionID)
	} else if ctx.Err() == nil {
		slog.Debug("browser: detach a paused child target", "kind", child.kind, "error", err)
		if errors.Is(err, context.DeadlineExceeded) {
			_ = p.proc.conn.Close()
		}
	}
}

func (p *Page) detachChild(sessionID string) {
	p.s.mu.Lock()
	child := p.children[sessionID]
	delete(p.children, sessionID)
	p.s.mu.Unlock()
	if child != nil {
		child.cancel()
		child.events.Close()
		p.worldsCleared(sessionID)
	}
}

// ring keeps the newest entries up to its capacity. Each caller has its own
// read cursor, so an agent's reads never hide entries from the user's.
type ring[T any] struct {
	capacity int
	entries  []ringItem[T]
	next     uint64
	cursors  map[string]uint64
	// evict, when set, receives each entry that leaves the ring to make room.
	evict func(T)
}

type ringItem[T any] struct {
	seq   uint64
	value T
}

func newRing[T any](capacity int) *ring[T] {
	return &ring[T]{capacity: capacity, cursors: map[string]uint64{}}
}

// add appends value and returns its sequence number, from 1.
func (r *ring[T]) add(value T) uint64 {
	r.next++
	r.entries = append(r.entries, ringItem[T]{seq: r.next, value: value})
	if len(r.entries) > r.capacity {
		if r.evict != nil {
			r.evict(r.entries[0].value)
		}
		// Clear the slot so that the dropped value is collectable, then
		// reslice: the next append that outgrows the array copies only the
		// live entries, so an add costs O(1) amortized.
		r.entries[0] = ringItem[T]{}
		r.entries = r.entries[1:]
	}
	return r.next
}

// lastSeq is the sequence number of the newest entry, or 0.
func (r *ring[T]) lastSeq() uint64 { return r.next }

// read returns the entries that keep accepts: every entry when includeRead,
// else only those after the caller's cursor. It returns at most limit of them,
// oldest first, and moves the caller's cursor past what it returned.
func (r *ring[T]) read(caller string, includeRead bool, limit int, keep func(T) bool) (out []T, truncated bool) {
	cursor := r.cursors[caller]
	var last uint64
	for _, item := range r.entries {
		if !includeRead && item.seq <= cursor {
			continue
		}
		if keep != nil && !keep(item.value) {
			last = item.seq
			continue
		}
		if limit > 0 && len(out) >= limit {
			truncated = true
			break
		}
		out = append(out, item.value)
		last = item.seq
	}
	if last > cursor {
		r.cursors[caller] = last
	}
	return out, truncated
}

// readWhile returns the entries after the caller's cursor (every entry when
// includeRead), oldest first, while accept takes them. It stops at the first
// entry that accept refuses, reports that more remain, and moves the caller's
// cursor past what it returned.
func (r *ring[T]) readWhile(caller string, includeRead bool, accept func(T) bool) (out []T, truncated bool) {
	cursor := r.cursors[caller]
	var last uint64
	for _, item := range r.entries {
		if !includeRead && item.seq <= cursor {
			continue
		}
		if !accept(item.value) {
			truncated = true
			break
		}
		out = append(out, item.value)
		last = item.seq
	}
	if last > cursor {
		r.cursors[caller] = last
	}
	return out, truncated
}

// since returns the entries after seq, oldest first.
func (r *ring[T]) since(seq uint64) []T {
	var out []T
	for _, item := range r.entries {
		if item.seq > seq {
			out = append(out, item.value)
		}
	}
	return out
}
