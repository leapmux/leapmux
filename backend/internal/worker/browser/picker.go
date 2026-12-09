package browser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	cdpcss "github.com/chromedp/cdproto/css"
	"github.com/chromedp/cdproto/debugger"
	cdpdom "github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/overlay"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
	"github.com/leapmux/leapmux/util/validate"
)

const (
	// maxPicks is how many picks a session keeps.
	maxPicks = 50
	// defaultPicksLimit and maxPicksLimit are BrowserPicksQuery.limit's
	// default and maximum.
	defaultPicksLimit = 10
	maxPicksLimit     = maxPicks
	// maxPicksBytes stops a picks response before it passes 8 MiB.
	maxPicksBytes = 8 << 20

	// The size of one pick. A picks response holds at most maxPicks picks and
	// stops before maxPicksBytes, so each pick gets an equal share of it:
	//
	//	maxPickBytes     = maxPicksBytes / maxPicks
	//	maxPickCropBytes = maxPickBytes - maxPickFieldsBytes - pickCropFieldBytes
	//
	// A pick's fields other than its crop stay under maxPickFieldsBytes,
	// because limitPick cuts each field that the page can make long to the
	// caps below. Its crop takes the rest of the share, less the crop field's
	// own tag and length. Every kept pick then fits one response, as
	// TestAPickOfAMaximalElementFitsItsShareOfAReply checks with a pick whose
	// every field is at its cap.
	maxPickBytes       = maxPicksBytes / maxPicks
	maxPickFieldsBytes = 48 << 10
	// pickCropFieldBytes is the crop field's tag, one byte, and its length, a
	// varint of at most three bytes for a length under 2 MiB.
	pickCropFieldBytes = 4
	maxPickCropBytes   = maxPickBytes - maxPickFieldsBytes - pickCropFieldBytes

	// The caps of the text fields of a pick that the page can make long.
	// limitPick cuts a longer text and ends it with "…".
	maxPickURLBytes        = 2048
	maxPickTextBytes       = 512
	maxPickStyleValueBytes = 256
	maxOuterHTMLBytes      = 2048
	// maxPickLocatorBytes and maxPickSourceFileBytes cap a pick's locator and
	// its source file. A longer one is left out instead of cut: a cut locator
	// or path points nowhere.
	maxPickLocatorBytes    = 512
	maxPickSourceFileBytes = 1024

	// pickCropMargin surrounds a pick's crop.
	pickCropMargin = 8
	// maxPickCropPixels caps the pixels of a crop's first capture, so the
	// crop of a large element does not capture megapixels only to scale them
	// down.
	maxPickCropPixels = 1 << 20
	// maxCropCaptures caps the captures of one crop. A crop that still does
	// not fit maxPickCropBytes after them is left out of the pick.
	maxCropCaptures = 4
	// pickErrorWindow is how far back a pick lists the page's errors.
	pickErrorWindow = 60 * time.Second
	// pickTimeout limits the build of one pick.
	pickTimeout = 30 * time.Second
	// pickSubscriberBuffer is how many picks a slow stream may hold before it
	// misses one; the picks query still returns it.
	pickSubscriberBuffer = 8
)

// pickStyleProperties are the computed styles that a pick lists.
var pickStyleProperties = []string{
	"display", "position", "width", "height", "margin", "padding", "color",
	"background-color", "font-family", "font-size", "font-weight", "line-height",
	"border", "border-radius", "gap", "flex-direction", "justify-content",
	"align-items", "z-index", "opacity",
}

//go:embed pick_source.js
var pickSourceScript string

// pickHighlight is the picker's highlight: the teal of primary actions, at
// 25 % for the content and in full for the border, with Chromium's info box.
func pickHighlight() *overlay.HighlightConfig {
	c := contracts.PrimaryLightRGB
	teal := func(alpha float64) *cdp.RGBA {
		return &cdp.RGBA{R: int64(c[0]), G: int64(c[1]), B: int64(c[2]), A: alpha}
	}
	return &overlay.HighlightConfig{ShowInfo: true, ContentColor: teal(0.25), BorderColor: teal(1)}
}

// pickerState holds a session's picker activation, retained picks, and source
// lookup caches. All fields except sourceMaps (which has its own lock) are
// guarded by Session.mu.
type pickerState struct {
	picker          *pickerActivation
	pickerControl   *pickerActivation
	picks           *ring[*leapmuxv1.BrowserPick]
	pickSubscribers map[chan *leapmuxv1.BrowserPick]struct{}
	nextPick        int
	sources         *sourceIndex
	sourceMaps      *sourceMaps
}

// pickerActivation identifies one activation, including an inspect event
// that has already claimed it. The session's mu guards its fields, and
// overlayMu serializes highlight clears against overlay teardown (ordered
// after actionMu and before s.mu).
type pickerActivation struct {
	id                   string
	page                 *Page
	started              bool
	claimed              bool
	stopped              bool
	highlightedSessionID string
	highlightViewerID    string
	overlayMu            sync.Mutex
	// inspectDone closes when an in-flight onInspectNode finishes.
	inspectDone chan struct{}
	// The action lock serializes installation and guards this set.
	inspectEnabled map[string]struct{}
}

func (p *Page) pickerForPageLocked() *pickerActivation {
	if picker := p.s.picker; picker != nil && picker.page == p && picker.started && !picker.claimed {
		return picker
	}
	return nil
}

// PickerActive reports whether the picker runs.
func (s *Session) PickerActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.picker != nil
}

// SetPicker starts the picker for the active page or stops the supplied
// activation. A start during another activation leaves that activation
// running. A stop for a finished activation has no effect.
func (s *Session) SetPicker(ctx context.Context, active bool, activationID string) error {
	if activationID == "" || len(activationID) > 128 {
		return &ArgumentError{Message: "the picker needs an activation ID of 1 to 128 bytes"}
	}
	if !active {
		s.mu.Lock()
		picker := s.picker
		if picker == nil || picker.id != activationID {
			s.mu.Unlock()
			return nil
		}
		s.clearPickerLocked()
		s.mu.Unlock()
		s.actionMu.Lock()
		defer s.actionMu.Unlock()
		s.finishPicker(picker)
		return nil
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	if s.picker != nil {
		s.mu.Unlock()
		return nil
	}
	page := s.readyPageLocked(s.active)
	if page == nil {
		s.mu.Unlock()
		return &NotFoundError{Message: msgNoPage}
	}
	picker := &pickerActivation{
		id:             activationID,
		page:           page,
		inspectDone:    make(chan struct{}),
		inspectEnabled: make(map[string]struct{}),
	}
	s.picker = picker
	takeControl := s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	if takeControl || s.pickerControl != nil {
		// If a new picker starts during cleanup, it now holds the temporary
		// control and will give it back when it ends.
		s.pickerControl = picker
	}
	var finishControlChange func()
	if takeControl {
		// Before the action lock: taking control cancels the agent's action
		// in flight, which holds the lock.
		finishControlChange = s.setControllerLocked(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	}
	s.mu.Unlock()
	if finishControlChange != nil {
		finishControlChange()
	}

	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	if err := s.startPicker(ctx, picker); err != nil {
		s.stopPicker(picker)
		return err
	}
	return nil
}

// pickerSessions are the CDP sessions of a page that the picker inspects:
// the page's own and each out-of-process iframe's.
func (p *Page) pickerSessions() []string {
	return append([]string{p.sessionID}, p.iframeSessions()...)
}

// startPicker enables inspect mode on the activation's page and frames.
// The caller holds the action lock. Mark the picker started before listing
// the frames so a child that attaches meanwhile can enter inspect mode too.
func (s *Session) startPicker(ctx context.Context, picker *pickerActivation) error {
	s.mu.Lock()
	if s.picker != picker {
		s.mu.Unlock()
		return nil
	}
	picker.started = true
	s.mu.Unlock()
	for _, sessionID := range picker.page.pickerSessions() {
		if err := picker.enableOn(ctx, sessionID); err != nil {
			return err
		}
	}
	s.changed()
	return nil
}

// enableOn installs the overlay once for this activation and CDP session.
// A child finishing its setup may already have been included at picker start.
func (picker *pickerActivation) enableOn(ctx context.Context, sessionID string) error {
	if _, enabled := picker.inspectEnabled[sessionID]; enabled {
		return nil
	}
	if err := picker.page.inspect(ctx, sessionID, true); err != nil {
		return err
	}
	picker.inspectEnabled[sessionID] = struct{}{}
	return nil
}

// inspect starts node search or tears down the session's picker overlay.
func (p *Page) inspect(ctx context.Context, sessionID string, on bool) error {
	if !on {
		return p.callOn(ctx, sessionID, overlay.CommandDisable, nil, nil)
	}
	for _, method := range []string{overlay.CommandEnable, cdpcss.CommandEnable} {
		if err := p.callOn(ctx, sessionID, method, nil, nil); err != nil {
			return fmt.Errorf("start the picker (%s): %w", method, err)
		}
	}
	return p.searchForPickerNode(ctx, sessionID)
}

func (p *Page) searchForPickerNode(ctx context.Context, sessionID string) error {
	params := &overlay.SetInspectModeParams{Mode: overlay.InspectModeSearchForNode, HighlightConfig: pickHighlight()}
	if err := p.callOn(ctx, sessionID, overlay.CommandSetInspectMode, params, nil); err != nil {
		return fmt.Errorf("set the picker mode: %w", err)
	}
	return nil
}

// inspectAttachedChild follows the activation that observed the child. It
// must not enable an overlay after that activation's cleanup.
func (p *Page) inspectAttachedChild(picker *pickerActivation, sessionID string) {
	p.s.actionMu.Lock()
	defer p.s.actionMu.Unlock()
	p.s.mu.Lock()
	active := p.pickerForPageLocked() == picker && p.children[sessionID] != nil
	p.s.mu.Unlock()
	if active {
		ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
		defer cancel()
		if err := picker.enableOn(ctx, sessionID); err != nil {
			slog.Debug("browser: inspect a child frame", "error", err)
		}
	}
}

// stopPicker stops the supplied activation after a failed start. The caller
// holds the action lock.
func (s *Session) stopPicker(expected *pickerActivation) {
	s.mu.Lock()
	if expected == nil || expected != s.picker {
		s.mu.Unlock()
		return
	}
	s.clearPickerLocked()
	s.mu.Unlock()
	s.finishPicker(expected)
}

func (s *Session) clearPickerLocked() *pickerActivation {
	picker := s.picker
	s.picker = nil
	return picker
}

// finishPicker disables the detached activation's overlay and returns its
// temporary control. The caller holds the action lock.
func (s *Session) finishPicker(picker *pickerActivation) {
	picker.overlayMu.Lock()
	s.mu.Lock()
	picker.stopped = true
	replacement := s.picker
	disable := picker.started && !picker.claimed &&
		(replacement == nil || replacement.page != picker.page || !replacement.started)
	s.mu.Unlock()
	if disable {
		picker.page.stopInspecting()
	}
	picker.overlayMu.Unlock()
	s.mu.Lock()
	finish := s.returnPickerControlLocked(picker)
	s.mu.Unlock()
	finish()
}

func (s *Session) finishPickerAsync(picker *pickerActivation) {
	if picker != nil {
		go func() {
			s.actionMu.Lock()
			defer s.actionMu.Unlock()
			s.finishPicker(picker)
		}()
	}
}

// returnPickerControlLocked returns temporary control only while this
// activation owns it. Every explicit controller change clears that ownership.
func (s *Session) returnPickerControlLocked(picker *pickerActivation) func() {
	if s.pickerControl != picker {
		return s.changed
	}
	s.pickerControl = nil
	return s.setControllerLocked(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
}

// stopInspecting tears down each frame's overlay before the pick is published.
func (p *Page) stopInspecting() {
	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	defer cancel()
	for _, sessionID := range p.pickerSessions() {
		if err := p.inspect(ctx, sessionID, false); err != nil {
			slog.Debug("browser: stop the picker's inspect mode", "error", err)
		}
	}
}

// maxPickerIframeDepth caps recursive OOPIF descent in pickerPointer.
const maxPickerIframeDepth = 8

// pickerPointer clears the highlight of the frame that the pointer left: a
// session highlights the node under the pointer in its own frames only.
func (p *Page) pickerPointer(ctx context.Context, viewerID string, pt point) {
	p.s.mu.Lock()
	picker := p.pickerForPageLocked()
	var childByFrame map[cdp.FrameID]string
	var hasChildIframe map[string]bool
	if picker != nil {
		for sessionID, child := range p.children {
			if child.kind != "iframe" {
				continue
			}
			if childByFrame == nil {
				childByFrame = make(map[cdp.FrameID]string)
				hasChildIframe = make(map[string]bool)
			}
			childByFrame[cdp.FrameID(child.targetID)] = sessionID
			hasChildIframe[child.parentSessionID] = true
		}
	}
	p.s.mu.Unlock()
	if picker == nil {
		return
	}
	target := p.sessionID
	curPoint := pt
	var visited map[string]bool
	for depth := 0; depth < maxPickerIframeDepth && hasChildIframe[target]; depth++ {
		hit, err := p.nodeAtViewportPoint(ctx, target, int64(math.Round(curPoint.x)), int64(math.Round(curPoint.y)))
		if err != nil {
			break
		}
		var desc cdpdom.DescribeNodeResult
		if err := p.callOn(ctx, target, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: hit.BackendNodeID}, &desc); err != nil || desc.Node == nil || desc.Node.FrameID == "" {
			break
		}
		childSession := childByFrame[desc.Node.FrameID]
		if childSession == "" {
			break
		}
		if visited == nil {
			visited = map[string]bool{p.sessionID: true}
		}
		if visited[childSession] {
			break
		}
		visited[childSession] = true
		parentSession := target
		target = childSession
		if !hasChildIframe[target] {
			// Leaf OOPIF (including 1-level OOPIFs): skip readIframePlacement
			// so 1-level OOPIF hover incurs zero extra round trips.
			break
		}
		placement, err := p.readIframePlacement(ctx, parentSession, desc.Node.FrameID)
		if err != nil {
			break
		}
		curPoint = placement.fromParent(curPoint)
	}
	picker.overlayMu.Lock()
	defer picker.overlayMu.Unlock()
	p.s.mu.Lock()
	if picker.stopped || p.pickerForPageLocked() != picker {
		p.s.mu.Unlock()
		return
	}
	previous := picker.highlightedSessionID
	picker.highlightedSessionID = target
	picker.highlightViewerID = viewerID
	p.s.mu.Unlock()
	if previous != target {
		p.clearPickerHighlight(ctx, previous)
	}
}

// pickerPointerLeave clears the departing viewer's highlight in this
// activation. A later move can highlight again without restarting the picker.
func (s *Session) pickerPointerLeave(ctx context.Context, viewerID, activationID string) {
	s.mu.Lock()
	picker := s.picker
	if picker == nil || picker.claimed || picker.stopped || picker.id != activationID || picker.highlightViewerID != viewerID {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	picker.overlayMu.Lock()
	defer picker.overlayMu.Unlock()
	s.mu.Lock()
	if s.picker != picker || picker.claimed || picker.stopped || picker.highlightViewerID != viewerID {
		s.mu.Unlock()
		return
	}
	highlighted := picker.highlightedSessionID
	picker.highlightedSessionID = ""
	picker.highlightViewerID = ""
	s.mu.Unlock()
	picker.page.clearPickerHighlight(ctx, highlighted)
}

// clearPickerHighlight replaces Chromium's search tool, which holds its last
// hovered node. Overlay.hideHighlight leaves the search tool in place.
func (p *Page) clearPickerHighlight(ctx context.Context, sessionID string) {
	if sessionID != "" {
		if err := p.searchForPickerNode(ctx, sessionID); err != nil {
			slog.Debug("browser: clear the picker's highlight", "error", err)
		}
	}
}

// onInspectNode consumes the activation that received the event. Overlay
// teardown runs under the action lock, then buildPick runs without holding
// actionMu so slow captures, source-map fetches, and disk walks do not block
// session actions.
func (p *Page) onInspectNode(picker *pickerActivation, sessionID string, backendNodeID cdp.BackendNodeID) {
	s := p.s
	s.actionMu.Lock()
	s.mu.Lock()
	if picker == nil || p.pickerForPageLocked() != picker {
		s.mu.Unlock()
		s.actionMu.Unlock()
		return
	}
	picker.claimed = true
	s.mu.Unlock()

	picker.overlayMu.Lock()
	s.mu.Lock()
	picker.stopped = true
	s.mu.Unlock()
	p.stopInspecting()
	picker.overlayMu.Unlock()
	s.actionMu.Unlock()

	defer func() {
		if picker.inspectDone != nil {
			close(picker.inspectDone)
		}
	}()

	ctx, cancel := context.WithTimeout(p.ctx, pickTimeout)
	defer cancel()
	pick, err := p.buildPick(ctx, sessionID, backendNodeID)
	s.mu.Lock()
	if s.picker != picker {
		s.mu.Unlock()
		return
	}
	s.clearPickerLocked()
	finish := s.returnPickerControlLocked(picker)
	if err == nil {
		// A frame detach or a refreshed frame tree can also invalidate a ref.
		// Commit the pick and notify subscribers while the document and
		// controller decisions are ordered by the session lock.
		if _, refErr := s.refs.Resolve(pick.GetRef()); refErr == nil && !p.stopped && s.readyPageLocked(s.active) == p {
			s.publishPickLocked(pick)
		}
	}
	s.mu.Unlock()
	finish()
	if err != nil {
		slog.Warn("browser: build a pick", "tab_id", s.tabID, "error", err)
	}
}

func (s *Session) publishPickLocked(pick *leapmuxv1.BrowserPick) {
	s.picks.add(pick)
	for ch := range s.pickSubscribers {
		select {
		case ch <- pick:
		default:
			slog.Debug("browser: a stream missed a pick; the picks query still returns it", "tab_id", s.tabID)
		}
	}
}

// SubscribePicks returns a channel of the session's new picks, and a
// function that ends the subscription.
func (s *Session) SubscribePicks() (<-chan *leapmuxv1.BrowserPick, func()) {
	ch := make(chan *leapmuxv1.BrowserPick, pickSubscriberBuffer)
	s.mu.Lock()
	s.pickSubscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.pickSubscribers, ch)
		s.mu.Unlock()
	}
}

// Picks reads the session's picks for a caller, newest last. Without
// include_read it returns only the picks that the caller has not read. When
// pick_id is set, it returns only that retained pick without advancing the
// caller's read cursor. It stops before the response passes 8 MiB and sets
// truncated.
func (s *Session) Picks(caller string, q *leapmuxv1.BrowserPicksQuery) (*leapmuxv1.BrowserPicksResult, error) {
	limit, err := limitOf(q.GetLimit(), defaultPicksLimit, maxPicksLimit, "the picks limit")
	if err != nil {
		return nil, err
	}
	if pickID := q.GetPickId(); pickID != "" {
		pick, err := s.PickByID(pickID)
		if err != nil {
			var notFound *NotFoundError
			if errors.As(err, &notFound) {
				return &leapmuxv1.BrowserPicksResult{}, nil
			}
			return nil, err
		}
		return &leapmuxv1.BrowserPicksResult{Picks: []*leapmuxv1.BrowserPick{pick}}, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	count, size := 0, 0
	picks, truncated := s.picks.readWhile(caller, q.GetIncludeRead(), func(pick *leapmuxv1.BrowserPick) bool {
		next := proto.Size(pick)
		if count == limit || size+next > maxPicksBytes {
			return false
		}
		count++
		size += next
		return true
	})
	return &leapmuxv1.BrowserPicksResult{Picks: picks, Truncated: truncated}, nil
}

// PickByID returns a copy of a retained pick by ID without opening Chromium or
// advancing any caller's pick cursor.
func (s *Session) PickByID(pickID string) (*leapmuxv1.BrowserPick, error) {
	if pickID == "" {
		return nil, &ArgumentError{Message: "pick_id is required"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if pick, ok := s.picks.findLast(func(p *leapmuxv1.BrowserPick) bool { return p.GetPickId() == pickID }); ok {
		return proto.CloneOf(pick), nil
	}
	return nil, &NotFoundError{Message: fmt.Sprintf("this browser tab has no pick %q", pickID)}
}

// pickInfoFn reads what a pick needs of an element in LeapMux's world, where
// the page's own scripts cannot change the DOM methods that it calls.
const pickInfoFn = `function(styleNames) {
	` + passwordFieldJS + `
	const e = this;
	const sliceSafe = (s, max) => {
		if (s.length <= max) return s;
		const end = (s.charCodeAt(max - 1) & 0xFC00) === 0xD800 ? max - 1 : max;
		return s.slice(0, end);
	};
	const attrId = (el) => (el.getAttribute ? el.getAttribute('id') : '') || '';
	const attrClass = (el) => (el.getAttribute ? el.getAttribute('class') : (typeof el.className === 'string' ? el.className : '')) || '';
	const parentEl = (el) => el.parentElement || (el.getRootNode && el.getRootNode().host) || null;
	const tag = e.tagName ? e.tagName.toLowerCase() : '';
	const testAttr = ['data-testid', 'data-test-id', 'data-test', 'data-qa'].find((a) => e.hasAttribute && e.hasAttribute(a));
	const segment = (el) => {
		let s = el.tagName.toLowerCase();
		const id = attrId(el);
		if (id) return s + '#' + CSS.escape(id);
		const parent = el.parentElement;
		if (parent) {
			const same = Array.from(parent.children).filter((c) => c.tagName === el.tagName);
			if (same.length > 1) s += ':nth-of-type(' + (same.indexOf(el) + 1) + ')';
		}
		return s;
	};
	const inShadow = !!(e.getRootNode && e.getRootNode().host);
	const css = [];
	if (!inShadow) {
		for (let el = e; el && el.nodeType === 1 && el !== document.documentElement; el = el.parentElement) {
			css.unshift(segment(el));
			if (attrId(el)) break;
		}
	}
	const path = [];
	for (let el = e; el && el.nodeType === 1 && el !== document.body && el !== document.documentElement; el = parentEl(el)) {
		let s = el.tagName.toLowerCase();
		const cls = attrClass(el).trim().split(/\s+/)[0];
		if (cls) s += '.' + cls;
		path.unshift(s);
	}
	const isSmallSubtree = (root, limit) => {
		let count = 0;
		const stack = [root];
		while (stack.length) {
			const cur = stack.pop();
			if (++count > limit) return false;
			for (let c = cur.firstChild; c; c = c.nextSibling) stack.push(c);
		}
		return true;
	};
	const escapeText = (s) => s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;');
	const serializeCapped = (root, maxLen) => {
		let out = '';
		const walk = (n) => {
			if (out.length >= maxLen) return;
			if (n.nodeType === 3) {
				out += escapeText(n.nodeValue || '');
				return;
			}
			if (n.nodeType !== 1) return;
			const shallow = n.cloneNode(false);
			const secret = isPasswordElement(n);
			if (secret) stripPasswordNode(shallow);
			const raw = shallow.outerHTML || '';
			if (secret || !n.firstChild) {
				out += raw;
				return;
			}
			const closeIdx = raw.lastIndexOf('</');
			if (closeIdx < 0) {
				out += raw;
				return;
			}
			out += raw.slice(0, closeIdx);
			for (let c = n.firstChild; c && out.length < maxLen; c = c.nextSibling) walk(c);
			if (out.length < maxLen) out += raw.slice(closeIdx);
		};
		walk(root);
		return sliceSafe(out, maxLen);
	};
	const collectTextCapped = (root, maxLen) => {
		let out = '';
		const skipTags = {SCRIPT: 1, STYLE: 1, NOSCRIPT: 1, TEMPLATE: 1};
		const walk = (n) => {
			if (out.length >= maxLen) return;
			if (n.nodeType === 3) {
				out += n.nodeValue || '';
				return;
			}
			if (n.nodeType !== 1) return;
			if (skipTags[(n.tagName || '').toUpperCase()] || isPasswordElement(n)) return;
			for (let c = n.firstChild; c && out.length < maxLen; c = c.nextSibling) walk(c);
		};
		walk(root);
		return out;
	};
	// Remove password values and text from the HTML and text returned by the picker.
	const selfPassword = isPasswordField(e);
	let rawText = '';
	let html = '';
	if (isSmallSubtree(e, 64)) {
		const clone = e.cloneNode(true);
		let redacted = selfPassword || hasPasswordSubtree(e);
		if (clone.nodeType === 1) {
			if (selfPassword) stripPasswordNode(clone);
			if (redactPasswordSubtree(clone)) redacted = true;
		}
		rawText = selfPassword ? '' : (redacted ? (clone.textContent || '') : (e.innerText ?? e.textContent ?? ''));
		html = sliceSafe(clone.outerHTML || '', 8192);
	} else {
		if (selfPassword) {
			const shallow = e.cloneNode(false);
			if (shallow.nodeType === 1) stripPasswordNode(shallow);
			html = sliceSafe(shallow.outerHTML || '', 8192);
		} else {
			rawText = collectTextCapped(e, 256);
			html = serializeCapped(e, 8192);
		}
	}
	const text = sliceSafe((rawText + '').trim().replace(/\s+/g, ' '), 40);
	const computed = getComputedStyle(e);
	const styles = styleNames.map((n) => [n, computed.getPropertyValue(n)]);
	return {
		tag,
		text,
		testAttr: testAttr || '',
		testId: testAttr ? e.getAttribute(testAttr) : '',
		cssPath: css.join(' > '),
		path: path.join(' > '),
		html,
		styles,
	};
}`

type pickInfo struct {
	Tag      string      `json:"tag"`
	Text     string      `json:"text"`
	TestAttr string      `json:"testAttr"`
	TestID   string      `json:"testId"`
	CSSPath  string      `json:"cssPath"`
	Path     string      `json:"path"`
	HTML     string      `json:"html"`
	Styles   [][2]string `json:"styles"`
}

// resolveIn resolves a backend node to an object of one world, or of the
// page's main world for a zero context.
func (p *Page) resolveIn(ctx context.Context, sessionID string, backend cdp.BackendNodeID, contextID runtime.ExecutionContextID) (*element, error) {
	var resolved cdpdom.ResolveNodeResult
	if err := p.callOn(ctx, sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: backend, ExecutionContextID: contextID}, &resolved); err != nil {
		return nil, err
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return nil, fmt.Errorf("the picked node is gone")
	}
	return &element{p: p, sessionID: sessionID, objectID: resolved.Object.ObjectID}, nil
}

// resolvePickNode finds the document whose isolated world can resolve the
// inspected node. Several documents can share the event's CDP session.
func (p *Page) resolvePickNode(ctx context.Context, frames *pageFrames, sessionID string, backend cdp.BackendNodeID) (*pageFrame, *element, error) {
	for _, id := range frames.subtree(frames.main) {
		frame := frames.byID[id]
		if frame == nil || frame.ref.SessionID != sessionID {
			continue
		}
		contextID, err := p.worldContext(ctx, sessionID, id)
		if err != nil {
			continue
		}
		el, err := p.resolveIn(ctx, sessionID, backend, contextID)
		if err == nil {
			return frame, el, nil
		}
	}
	return nil, nil, errors.New("the picked node could not be read in LeapMux's world")
}

// buildPick builds the pick of a node that the inspect mode reported.
func (p *Page) buildPick(ctx context.Context, sessionID string, backend cdp.BackendNodeID) (*leapmuxv1.BrowserPick, error) {
	s := p.s
	s.mu.Lock()
	s.nextPick++
	pickID := "pick-" + strconv.Itoa(s.nextPick)
	s.mu.Unlock()
	pick := &leapmuxv1.BrowserPick{PickId: pickID, PageId: p.id, Url: SanitizeProvenanceURL(p.URL()), TimeUnixMs: s.m.clock.Now().UnixMilli()}

	frames, err := p.readFrames(ctx)
	if err != nil {
		return nil, err
	}
	frame, el, err := p.resolvePickNode(ctx, frames, sessionID, backend)
	if err != nil {
		return nil, err
	}
	defer el.release(ctx)
	var ax accessibility.GetPartialAXTreeResult
	if err := p.callOn(ctx, sessionID, accessibility.CommandGetPartialAXTree, &accessibility.GetPartialAXTreeParams{BackendNodeID: backend, FetchRelatives: ptrconv.Ptr(false)}, &ax); err == nil {
		for _, n := range ax.Nodes {
			if n.BackendDOMNodeID == backend || len(ax.Nodes) == 1 {
				pick.Role, pick.Name = axText(n.Role), axText(n.Name)
				break
			}
		}
	}
	ref := frame.ref
	ref.BackendNodeID = backend
	ref.Role = strings.ToLower(pick.Role)
	ref.Name = collapseSpace(pick.Name)
	pick.Ref = s.refs.Assign(ref)
	var info pickInfo
	if err := el.callOn(ctx, pickInfoFn, &info, jsonArg(pickStyleProperties)); err != nil {
		return nil, fmt.Errorf("read the picked element: %w", err)
	}
	pick.Locator = pickLocator(info, pick.Role, pick.Name)
	pick.ElementPath = info.Path
	pick.OuterHtml = info.HTML
	for _, style := range info.Styles {
		if style[1] != "" {
			pick.Styles = append(pick.Styles, &leapmuxv1.BrowserStyle{Property: style[0], Value: style[1]})
		}
	}
	pick.RecentErrors = p.recentErrors()
	if s.isAppHost(frames.byID[frames.main].host) && s.isAppHost(frame.host) {
		pick.Source = p.pickSource(ctx, sessionID, backend, sourceCheck{tag: info.Tag, text: info.Text})
	}
	// Resolve framework source before capturing the PNG crop so a slow
	// Page.captureScreenshot under load cannot exhaust pickTimeout and starve
	// fast source metadata extraction.
	placements, placeErr := p.iframePlacementsFromFrames(ctx, frames, sessionID, frame.ref.FrameID, false)
	if placeErr == nil {
		if box, err := p.borderBox(ctx, sessionID, backend, placements); err == nil && box != nil {
			pick.Box = box
			pick.CropPng = p.cropPNG(ctx, box)
		}
	}
	limitPick(pick)
	pick.Block = formatPickBlock(s.tabID, pick)
	return pick, nil
}

// limitPick cuts each field of a pick that the page can make long to its cap,
// so the pick without its crop stays under maxPickFieldsBytes. A cut text ends
// with "…". A locator or a source file over its cap is left out instead, since
// a cut one points nowhere. The block, which the caller formats from the
// fields afterwards, then stays under the limit too.
func limitPick(pick *leapmuxv1.BrowserPick) {
	pick.Url = capUTF8(stripNUL(pick.GetUrl()), maxPickURLBytes)
	pick.Role = capUTF8(stripNUL(pick.GetRole()), maxPickTextBytes)
	pick.Name = capUTF8(stripNUL(pick.GetName()), maxPickTextBytes)
	if len(pick.GetLocator()) > maxPickLocatorBytes {
		pick.Locator = ""
	}
	pick.ElementPath = capUTF8(stripNUL(pick.GetElementPath()), maxPickTextBytes)
	pick.OuterHtml = capUTF8(stripNUL(pick.GetOuterHtml()), maxOuterHTMLBytes)
	if len(pick.GetStyles()) > len(pickStyleProperties) {
		pick.Styles = pick.Styles[:len(pickStyleProperties)]
	}
	for _, style := range pick.GetStyles() {
		style.Property = capUTF8(style.GetProperty(), maxPickTextBytes)
		style.Value = capUTF8(style.GetValue(), maxPickStyleValueBytes)
	}
	if extra := len(pick.GetRecentErrors()) - maxPickErrors; extra > 0 {
		pick.RecentErrors = pick.RecentErrors[extra:]
	}
	for _, entry := range pick.GetRecentErrors() {
		entry.Text = capUTF8(entry.GetText(), maxPickTextBytes)
		entry.Url = capUTF8(entry.GetUrl(), maxPickTextBytes)
	}
	if source := pick.GetSource(); source != nil {
		if len(source.GetFile()) > maxPickSourceFileBytes {
			pick.Source = nil
		} else {
			source.Component = capUTF8(source.GetComponent(), maxPickTextBytes)
			source.Framework = capUTF8(source.GetFramework(), maxPickTextBytes)
		}
	}
}

// pickLocator is the first of these that fits maxPickLocatorBytes: a test id
// selector, a role-and-name locator, or a CSS path; empty when none does.
func pickLocator(info pickInfo, role, name string) string {
	var candidates []string
	if info.TestAttr != "" && info.TestID != "" {
		candidates = append(candidates, fmt.Sprintf("css=[%s=%s]", info.TestAttr, quoteCSSString(info.TestID)))
	}
	if role != "" && role != "generic" && role != "none" && strings.TrimSpace(name) != "" {
		candidates = append(candidates, fmt.Sprintf("role=%s[name=%s]", role, quoteJSONNoHTML(collapseSpace(name))))
	}
	if info.CSSPath != "" {
		candidates = append(candidates, "css="+info.CSSPath)
	}
	for _, candidate := range candidates {
		if len(candidate) <= maxPickLocatorBytes {
			return candidate
		}
	}
	return ""
}

// quoteCSSString formats s as a double-quoted CSS string without HTML-escaping
// `<`, `>`, or `&`.
func quoteCSSString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, "\\%x ", r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// quoteJSONNoHTML JSON-quotes s without escaping `<`, `>`, or `&`.
func quoteJSONNoHTML(s string) string {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(buf.String(), "\n")
}

// capUTF8 cuts s at maxBytes on a UTF-8 boundary, ending it with "…".
func capUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes && utf8.ValidString(s) {
		return s
	}
	const ellipsis = "…"
	if maxBytes < len(ellipsis) {
		return ""
	}
	return validate.TruncateToBytes(strings.ToValidUTF8(s, ""), maxBytes-len(ellipsis)) + ellipsis
}

// borderBox is a node's border box in the page viewport.
func (p *Page) borderBox(ctx context.Context, sessionID string, backend cdp.BackendNodeID, placements []iframePlacement) (*leapmuxv1.BrowserRect, error) {
	var model cdpdom.GetBoxModelResult
	if err := p.callOn(ctx, sessionID, cdpdom.CommandGetBoxModel, &cdpdom.GetBoxModelParams{BackendNodeID: backend}, &model); err != nil || model.Model == nil || len(model.Model.Border) < 8 {
		return nil, err
	}
	rect := quadsRect([]cdpdom.Quad{model.Model.Border})
	if rect == nil {
		return nil, nil
	}
	return placeRect(rect, placements), nil
}

// cropPNG captures a PNG of a box with a margin, at most maxPickCropBytes;
// nil when a capture fails, or when no scale makes the PNG fit.
//
// A PNG grows about with its pixel count, so the first capture takes at most
// maxPickCropPixels device pixels, and each capture that does not fit shrinks
// the next one's area by its overshoot, and a margin more.
func (p *Page) cropPNG(ctx context.Context, box *leapmuxv1.BrowserRect) []byte {
	var metrics cdppage.GetLayoutMetricsResult
	if err := p.call(ctx, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil || metrics.CSSVisualViewport == nil {
		return nil
	}
	visual := metrics.CSSVisualViewport
	x := max(0, box.GetX()-pickCropMargin)
	y := max(0, box.GetY()-pickCropMargin)
	right := box.GetX() + box.GetWidth() + pickCropMargin
	bottom := box.GetY() + box.GetHeight() + pickCropMargin
	width := right - x
	height := bottom - y
	if width < 1 || height < 1 {
		return nil
	}
	data, _, err := p.captureClip(ctx, captureClipOptions{
		clip:          &cdppage.Viewport{X: x + visual.PageX, Y: y + visual.PageY, Width: width, Height: height},
		format:        cdppage.CaptureScreenshotFormatPng,
		maxPixels:     maxPickCropPixels,
		maxBytes:      maxPickCropBytes,
		maxAttempts:   maxCropCaptures,
		minScaledSide: 1,
		pauseMode:     capturePauseScreencast,
	})
	if err != nil {
		return nil
	}
	return data
}

// recentErrors are the page's newest console errors of the last minute, at
// most maxPickErrors, oldest first.
func (p *Page) recentErrors() []*leapmuxv1.BrowserConsoleEntry {
	since := p.s.m.clock.Now().Add(-pickErrorWindow).UnixMilli()
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	entries := p.console.since(0)
	var out []*leapmuxv1.BrowserConsoleEntry
	for i := len(entries) - 1; i >= 0 && len(out) < maxPickErrors; i-- {
		if entry := entries[i]; entry.GetLevel() == leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR && entry.GetTimeUnixMs() >= since {
			out = append(out, proto.CloneOf(entry))
		}
	}
	slices.Reverse(out)
	return out
}

// sourceReport is what pick_source.js returns.
type sourceReport struct {
	File        string `json:"file"`
	URL         string `json:"url"`
	Line        int    `json:"line"`
	Column      int    `json:"column"`
	Component   string `json:"component"`
	Framework   string `json:"framework"`
	ProjectPath string `json:"projectPath"`
}

func clampInt32(n int) int32 {
	if n <= 0 {
		return 0
	}
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(n)
}

// pickSource reads a picked node's source location in the page's main world
// and turns it into a checked file inside the session's working directory.
// Every failure is no source.
func (p *Page) pickSource(ctx context.Context, sessionID string, backend cdp.BackendNodeID, el sourceCheck) *leapmuxv1.BrowserSourceLocation {
	root := p.s.workingDir()
	if root == "" {
		return nil
	}
	e, err := p.resolveIn(ctx, sessionID, backend, 0)
	if err != nil {
		return nil
	}
	defer e.release(ctx)
	var report *sourceReport
	if err := e.callOn(ctx, pickSourceScript, &report); err != nil || report == nil {
		return nil
	}
	file, line, column := report.File, report.Line, report.Column
	if report.URL != "" {
		mapped, ok := p.mapStackFrame(ctx, sessionID, report.URL, line, column)
		if !ok {
			return nil
		}
		file, line, column = mapped.file, mapped.line, mapped.column
	}
	if el.component == "" {
		el.component = report.Component
	}
	index := p.s.sourceIndexFor(root)
	confirmedRel := ""
	resolved, ok := resolveSourcePath(root, index, file, report.ProjectPath, func(file sourceFile) bool {
		if line > 0 && confirmsSourceLine(file.file, line, el) {
			confirmedRel = file.rel
			return true
		}
		return false
	})
	if !ok {
		return nil
	}
	defer func() { _ = resolved.file.Close() }()
	location := &leapmuxv1.BrowserSourceLocation{
		Framework: report.Framework,
		Component: report.Component,
		File:      resolved.rel,
		Line:      clampInt32(line),
		Column:    clampInt32(column),
	}
	if line > 0 && confirmedRel != resolved.rel {
		checked, approximate := checkSourceLine(resolved.file, line, el)
		if checked != line {
			location.Column = 0
		}
		location.Line, location.Approximate = clampInt32(checked), approximate
	}
	return location
}

type mappedFrame struct {
	file         string
	line, column int
}

// mapStackFrame maps a React 19 stack frame through the source map of the
// exact script that ran: the script whose URL, ?t= included, the frame
// specifies. Fetching the module again would return the newest transform,
// which maps a stale frame to nothing.
func (p *Page) mapStackFrame(ctx context.Context, sessionID, frameURL string, line, column int) (mappedFrame, bool) {
	consumer, ok := p.s.sourceMaps.mapperFor(ctx, sessionID, frameURL, func(ctx context.Context) (*sourcemapConsumer, error) {
		mapURL, err := p.scriptSourceMapURL(ctx, sessionID, frameURL)
		if err != nil {
			return nil, err
		}
		return loadSourceMap(ctx, frameURL, mapURL, p.s.fetchThroughProxy)
	})
	if !ok {
		return mappedFrame{}, false
	}
	source, origLine, origColumn, ok := mapStackFrame(consumer, line, column)
	if !ok {
		return mappedFrame{}, false
	}
	return mappedFrame{file: sourcePathOf(source), line: origLine, column: origColumn}, true
}

// scriptSourceMapURL reads the source map URL of a loaded script. It enables
// the debugger, which sends Debugger.scriptParsed for every loaded script
// before its answer, with every pause skipped, so a `debugger;` statement
// does not stop the page, then disables it again. Every parsed script URL seen
// in that pass is cached until the next navigation.
func (p *Page) scriptSourceMapURL(ctx context.Context, sessionID, scriptURL string) (string, error) {
	if mapURL, ok := p.s.sourceMaps.scriptMapURL(sessionID, scriptURL); ok {
		return mapURL, nil
	}
	p.s.mu.Lock()
	signal := p.dialogSignal
	p.s.mu.Unlock()
	select {
	case <-signal:
		return "", errDialogOpen
	default:
	}
	generation := p.s.sourceMaps.currentGeneration(sessionID)
	events := p.proc.conn.Subscribe(sessionID)
	defer events.Close()
	enable, err := p.proc.conn.StartContext(ctx, sessionID, debugger.CommandEnable, &debugger.EnableParams{})
	if err != nil {
		return "", err
	}
	defer func() {
		disableCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
		defer cancel()
		_ = p.callOn(disableCtx, sessionID, debugger.CommandDisable, nil, nil)
	}()
	skip, err := p.proc.conn.StartContext(ctx, sessionID, debugger.CommandSetSkipAllPauses, &debugger.SetSkipAllPausesParams{Skip: true})
	if err != nil {
		enable.Forget()
		return "", err
	}
	if err := enable.WaitUntil(ctx, signal, nil); err != nil {
		skip.Forget()
		if errors.Is(err, cdpconn.ErrStopped) {
			return "", errDialogOpen
		}
		return "", &transientSourceMapError{err: err}
	}
	if err := skip.WaitUntil(ctx, signal, nil); err != nil {
		if errors.Is(err, cdpconn.ErrStopped) {
			return "", errDialogOpen
		}
		return "", &transientSourceMapError{err: err}
	}
	parsedURLs := map[string]string{}
	for {
		event, ok := events.TryNext()
		if !ok {
			break
		}
		if event.Method != "Debugger.scriptParsed" {
			continue
		}
		var parsed debugger.EventScriptParsed
		if decodeErr := cdpconn.DecodeEvent(event, &parsed); decodeErr == nil && parsed.URL != "" {
			if _, exists := parsedURLs[parsed.URL]; !exists || parsed.SourceMapURL != "" {
				parsedURLs[parsed.URL] = parsed.SourceMapURL
			}
		}
	}
	p.s.sourceMaps.recordScriptMaps(generation, sessionID, parsedURLs)
	found, hasFound := parsedURLs[scriptURL]
	if !hasFound {
		return "", fmt.Errorf("no loaded script has the URL %s", scriptURL)
	}
	return found, nil
}

// errSourceMapRedirectRefused marks a source-map HTTP redirect that leaves
// the app hosts, so it is treated as a permanent refusal rather than transient.
var errSourceMapRedirectRefused = errors.New("source map redirect refused")

// fetchThroughProxy fetches a URL through the session's egress proxy, at
// most 5 MB, as the page itself would reach it, refusing redirects that leave
// the session's app hosts.
func (s *Session) fetchThroughProxy(ctx context.Context, target string) ([]byte, error) {
	proxy := s.Proxy()
	if proxy == nil {
		return nil, errSessionClosed
	}
	client := &http.Client{
		Timeout: pageCallTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("%w: stopped after 10 redirects", errSourceMapRedirectRefused)
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("%w: non-http redirect to %s", errSourceMapRedirectRefused, req.URL)
			}
			if !s.isAppHost(req.URL.Hostname()) {
				return fmt.Errorf("%w: host %s is not an app host", errSourceMapRedirectRefused, req.URL.Hostname())
			}
			return nil
		},
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, address string) (net.Conn, error) {
				host, portText, err := net.SplitHostPort(address)
				if err != nil {
					return nil, err
				}
				port, err := strconv.ParseUint(portText, 10, 16)
				if err != nil {
					return nil, err
				}
				return proxy.Dial(ctx, host, uint16(port))
			},
		},
	}
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, errSourceMapRedirectRefused) {
			return nil, err
		}
		return nil, &transientSourceMapError{err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		statusErr := fmt.Errorf("fetch %s: %s", target, resp.Status)
		if resp.StatusCode == http.StatusRequestTimeout || resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
			return nil, &transientSourceMapError{err: statusErr}
		}
		return nil, statusErr
	}
	data, err := readCapped(resp.Body)
	if err != nil && !errors.Is(err, errSourceMapTooLarge) {
		return nil, &transientSourceMapError{err: err}
	}
	return data, err
}

// workingDir is the tab's working directory, where a pick's source must lie.
func (s *Session) workingDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.key.WorkingDir
}

// sourceIndexFor returns the session's index of root, made on first use.
func (s *Session) sourceIndexFor(root string) *sourceIndex {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sources == nil || s.sources.root != root {
		s.sources = newSourceIndexWithClock(root, s.m.clock)
	}
	return s.sources
}
