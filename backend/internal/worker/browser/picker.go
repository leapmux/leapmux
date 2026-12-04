package browser

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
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
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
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
	// cropShrinkMargin shrinks each new capture a little past the size that
	// the last one's overshoot predicts, so the next capture likely fits.
	cropShrinkMargin = 0.9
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

// PickerActive reports whether the picker runs.
func (s *Session) PickerActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pickerActive
}

// SetPicker turns the element picker on or off for the active page. It is a
// user's call. When an agent controls, the activation takes control for the
// user as SetController(USER) does, and records that the picker took it; the
// pick, a deactivation, and a navigation then give it back to the agents, so
// the agent can act on the pick at once.
func (s *Session) SetPicker(ctx context.Context, active bool) error {
	if !active {
		s.actionMu.Lock()
		defer s.actionMu.Unlock()
		s.stopPicker(true)
		return nil
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return err
	}
	if s.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
		// Before the action lock: taking control cancels the agent's action in
		// flight, which holds the lock.
		s.setController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, true)
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	if err := s.startPicker(ctx); err != nil {
		s.stopPicker(true)
		return err
	}
	return nil
}

// pickerSessions are the CDP sessions of a page that the picker inspects:
// the page's own and each out-of-process iframe's.
func (p *Page) pickerSessions() []string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	sessions := []string{p.sessionID}
	for sessionID, child := range p.children {
		if child.kind == "iframe" {
			sessions = append(sessions, sessionID)
		}
	}
	return sessions
}

// startPicker enables the inspect mode on the active page and its frames.
// The caller holds the action lock; on an error, the caller stops the picker.
//
// The picker is marked active before its frames are listed. A frame that
// attaches meanwhile is then either in the list, or sees the mark in
// attachChild, which records a frame before it reads the mark; with the
// order reversed, such a frame inspected nothing, and a click in it picked
// nothing.
func (s *Session) startPicker(ctx context.Context) error {
	p, err := s.page("")
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.pickerActive = true
	s.pickerPage = p
	s.highlighted = ""
	s.mu.Unlock()
	for _, sessionID := range p.pickerSessions() {
		if err := p.inspect(ctx, sessionID, true); err != nil {
			return err
		}
	}
	s.changed()
	return nil
}

// inspect turns the inspect mode of one session on or off.
func (p *Page) inspect(ctx context.Context, sessionID string, on bool) error {
	if !on {
		return p.callOn(ctx, sessionID, overlay.CommandSetInspectMode, &overlay.SetInspectModeParams{Mode: overlay.InspectModeNone}, nil)
	}
	for _, step := range []cdpStep{
		{overlay.CommandEnable, nil},
		{cdpcss.CommandEnable, nil},
		{overlay.CommandSetInspectMode, &overlay.SetInspectModeParams{Mode: overlay.InspectModeSearchForNode, HighlightConfig: pickHighlight()}},
	} {
		if err := p.callOn(ctx, sessionID, step.method, step.params, nil); err != nil {
			return fmt.Errorf("start the picker (%s): %w", step.method, err)
		}
	}
	return nil
}

// stopPicker turns the picker off. With restore, it gives control back to
// the agents when the picker took it.
func (s *Session) stopPicker(restore bool) {
	s.mu.Lock()
	wasActive := s.pickerActive
	p := s.pickerPage
	s.pickerActive = false
	s.pickerPage = nil
	s.highlighted = ""
	giveBack := restore && s.pickerTookControl
	s.mu.Unlock()
	if wasActive && p != nil {
		p.stopInspecting()
	}
	if giveBack {
		s.setController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, true)
	}
	if wasActive {
		s.changed()
	}
}

// stopInspecting turns the inspect mode of a page's sessions off.
func (p *Page) stopInspecting() {
	ctx, cancel := context.WithTimeout(p.ctx, pageCallTimeout)
	defer cancel()
	for _, sessionID := range p.pickerSessions() {
		if err := p.inspect(ctx, sessionID, false); err != nil {
			slog.Debug("browser: stop the picker's inspect mode", "error", err)
		}
	}
}

// pickerPointer clears the highlight of the frame that the pointer left: a
// session highlights the node under the pointer in its own frames only.
func (p *Page) pickerPointer(ctx context.Context, pt point) {
	target := p.sessionID
	var hit cdpdom.GetNodeForLocationResult
	if err := p.call(ctx, cdpdom.CommandGetNodeForLocation, &cdpdom.GetNodeForLocationParams{X: int64(pt.x), Y: int64(pt.y), IncludeUserAgentShadowDOM: ptr(true)}, &hit); err == nil {
		var desc cdpdom.DescribeNodeResult
		if err := p.call(ctx, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: hit.BackendNodeID}, &desc); err == nil && desc.Node != nil && desc.Node.FrameID != "" {
			if child := p.childOfFrame(desc.Node.FrameID); child != "" {
				target = child
			}
		}
	}
	p.s.mu.Lock()
	previous := p.s.highlighted
	p.s.highlighted = target
	p.s.mu.Unlock()
	if previous != "" && previous != target {
		_ = p.callOn(ctx, previous, overlay.CommandHideHighlight, nil, nil)
	}
}

// childOfFrame is the session of the out-of-process iframe whose root frame
// is frameID; empty when none is.
func (p *Page) childOfFrame(frameID cdp.FrameID) string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	for sessionID, child := range p.children {
		if string(child.targetID) == string(frameID) {
			return sessionID
		}
	}
	return ""
}

// onInspectNode turns a click of the inspect mode into a pick: it turns the
// picker off, builds the pick, records it, and gives control back when the
// picker took it.
func (p *Page) onInspectNode(sessionID string, backendNodeID cdp.BackendNodeID) {
	s := p.s
	s.mu.Lock()
	if !s.pickerActive || s.pickerPage != p {
		s.mu.Unlock()
		return
	}
	s.mu.Unlock()
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	ctx, cancel := context.WithTimeout(p.ctx, pickTimeout)
	defer cancel()
	pick, err := p.buildPick(ctx, sessionID, backendNodeID)
	s.stopPicker(true)
	if err != nil {
		slog.Warn("browser: build a pick", "tab_id", s.tabID, "error", err)
		return
	}
	s.recordPick(pick)
}

// recordPick keeps a pick and sends it to every subscriber.
func (s *Session) recordPick(pick *leapmuxv1.BrowserPick) {
	s.mu.Lock()
	s.picks.add(pick)
	subscribers := make([]chan *leapmuxv1.BrowserPick, 0, len(s.pickSubscribers))
	for ch := range s.pickSubscribers {
		subscribers = append(subscribers, ch)
	}
	s.mu.Unlock()
	for _, ch := range subscribers {
		select {
		case ch <- pick:
		default:
			slog.Debug("browser: a stream missed a pick; the picks query still returns it", "tab_id", s.tabID)
		}
	}
	s.changed()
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
// include_read it returns only the picks that the caller has not read. It
// stops before the response passes 8 MiB and sets truncated.
func (s *Session) Picks(caller string, q *leapmuxv1.BrowserPicksQuery) (*leapmuxv1.BrowserPicksResult, error) {
	limit, err := limitOf(q.GetLimit(), defaultPicksLimit, maxPicksLimit, "the picks limit")
	if err != nil {
		return nil, err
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

// pickInfoFn reads what a pick needs of an element in LeapMux's world, where
// the page's own scripts cannot change the DOM methods that it calls.
const pickInfoFn = `function(styleNames) {
	` + passwordFieldJS + `
	const e = this;
	const tag = e.tagName ? e.tagName.toLowerCase() : '';
	const text = ((e.innerText || e.textContent || '') + '').trim().replace(/\s+/g, ' ').slice(0, 40);
	const testAttr = ['data-testid', 'data-test-id', 'data-test', 'data-qa'].find((a) => e.hasAttribute && e.hasAttribute(a));
	const segment = (el) => {
		let s = el.tagName.toLowerCase();
		if (el.id) return s + '#' + CSS.escape(el.id);
		const parent = el.parentElement;
		if (parent) {
			const same = Array.from(parent.children).filter((c) => c.tagName === el.tagName);
			if (same.length > 1) s += ':nth-of-type(' + (same.indexOf(el) + 1) + ')';
		}
		return s;
	};
	const css = [];
	for (let el = e; el && el.nodeType === 1 && el !== document.documentElement; el = el.parentElement) {
		css.unshift(segment(el));
		if (el.id) break;
	}
	const path = [];
	for (let el = e; el && el.nodeType === 1 && el !== document.body && el !== document.documentElement; el = el.parentElement) {
		let s = el.tagName.toLowerCase();
		const cls = typeof el.className === 'string' ? el.className.trim().split(/\s+/)[0] : '';
		if (cls) s += '.' + cls;
		path.unshift(s);
	}
	// The outer HTML drops the value attribute of every password field: the
	// password guard's rule (password.go), which a controlled input keeps in
	// step with what the user typed.
	const clone = e.cloneNode(true);
	const strip = (n) => {
		if (isPasswordField(n)) n.removeAttribute('value');
	};
	if (clone.nodeType === 1) {
		strip(clone);
		for (const el of clone.querySelectorAll('*')) strip(el);
	}
	const html = (clone.outerHTML || '').slice(0, 8192);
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

// pickRootFrame is the frame of a session that a pick's ref belongs to: the
// page's main frame, or an out-of-process iframe's root frame.
func (p *Page) pickRootFrame(ctx context.Context, sessionID string) (cdp.FrameID, cdp.LoaderID) {
	if sessionID == p.sessionID {
		p.s.mu.Lock()
		defer p.s.mu.Unlock()
		return p.mainFrameID, p.frames[p.mainFrameID]
	}
	var tree cdppage.GetFrameTreeResult
	if err := p.callOn(ctx, sessionID, cdppage.CommandGetFrameTree, nil, &tree); err != nil || tree.FrameTree == nil || tree.FrameTree.Frame == nil {
		return "", ""
	}
	return tree.FrameTree.Frame.ID, tree.FrameTree.Frame.LoaderID
}

// worldOf is the execution context of LeapMux's world for a session's frame,
// made when the frame has none.
func (p *Page) worldOf(ctx context.Context, sessionID string, frameID cdp.FrameID) (runtime.ExecutionContextID, bool) {
	p.s.mu.Lock()
	for key, w := range p.worlds {
		if key.sessionID == sessionID && w.frameID == frameID {
			p.s.mu.Unlock()
			return key.contextID, true
		}
	}
	p.s.mu.Unlock()
	if frameID == "" {
		return 0, false
	}
	var created cdppage.CreateIsolatedWorldResult
	if err := p.callOn(ctx, sessionID, cdppage.CommandCreateIsolatedWorld, &cdppage.CreateIsolatedWorldParams{FrameID: frameID, WorldName: isolatedWorldName}, &created); err != nil {
		return 0, false
	}
	return created.ExecutionContextID, true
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

// buildPick builds the pick of a node that the inspect mode reported.
func (p *Page) buildPick(ctx context.Context, sessionID string, backend cdp.BackendNodeID) (*leapmuxv1.BrowserPick, error) {
	s := p.s
	s.mu.Lock()
	s.nextPick++
	pickID := "pick-" + strconv.Itoa(s.nextPick)
	s.mu.Unlock()
	pick := &leapmuxv1.BrowserPick{PickId: pickID, PageId: p.id, Url: p.URL(), TimeUnixMs: s.m.clock.Now().UnixMilli()}

	frameID, loaderID := p.pickRootFrame(ctx, sessionID)
	var ax accessibility.GetPartialAXTreeResult
	if err := p.callOn(ctx, sessionID, accessibility.CommandGetPartialAXTree, &accessibility.GetPartialAXTreeParams{BackendNodeID: backend, FetchRelatives: ptr(false)}, &ax); err == nil {
		for _, n := range ax.Nodes {
			if n.BackendDOMNodeID == backend || len(ax.Nodes) == 1 {
				pick.Role, pick.Name = axText(n.Role), axText(n.Name)
				break
			}
		}
	}
	pick.Ref = s.refs.Assign(NodeRef{
		PageID: p.id, SessionID: sessionID, FrameID: frameID, LoaderID: loaderID, BackendNodeID: backend,
		Role: strings.ToLower(pick.Role), Name: collapseSpace(pick.Name),
	})

	var offsetX, offsetY float64
	if sessionID != p.sessionID {
		offsetX, offsetY = p.frameOffset(ctx, frameID)
	}
	contextID, _ := p.worldOf(ctx, sessionID, frameID)
	e, err := p.resolveIn(ctx, sessionID, backend, contextID)
	if err != nil && contextID != 0 {
		// A node of a nested frame belongs to another document: read it in
		// the main world.
		e, err = p.resolveIn(ctx, sessionID, backend, 0)
	}
	if err != nil {
		return nil, err
	}
	e.offsetX, e.offsetY = offsetX, offsetY
	var info pickInfo
	if err := e.callOn(ctx, pickInfoFn, &info, jsonArg(pickStyleProperties)); err != nil {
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
	if box, err := p.borderBox(ctx, sessionID, backend, offsetX, offsetY); err == nil && box != nil {
		pick.Box = box
		pick.CropPng = p.cropPNG(ctx, box)
	}
	pick.RecentErrors = p.recentErrors()
	if p.isAppPage() {
		pick.Source = p.pickSource(ctx, sessionID, backend, sourceCheck{tag: info.Tag, text: info.Text})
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
	pick.Url = capUTF8(pick.GetUrl(), maxPickURLBytes)
	pick.Role = capUTF8(pick.GetRole(), maxPickTextBytes)
	pick.Name = capUTF8(pick.GetName(), maxPickTextBytes)
	if len(pick.GetLocator()) > maxPickLocatorBytes {
		pick.Locator = ""
	}
	pick.ElementPath = capUTF8(pick.GetElementPath(), maxPickTextBytes)
	pick.OuterHtml = capUTF8(pick.GetOuterHtml(), maxOuterHTMLBytes)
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
		quoted, _ := json.Marshal(info.TestID)
		candidates = append(candidates, fmt.Sprintf("css=[%s=%s]", info.TestAttr, quoted))
	}
	if role != "" && role != "generic" && role != "none" && strings.TrimSpace(name) != "" {
		quoted, _ := json.Marshal(collapseSpace(name))
		candidates = append(candidates, fmt.Sprintf("role=%s[name=%s]", role, quoted))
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

// capUTF8 cuts s at max bytes on a character boundary, ending it with "…".
func capUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes - len("…")
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

// borderBox is a node's border box in the page viewport.
func (p *Page) borderBox(ctx context.Context, sessionID string, backend cdp.BackendNodeID, offsetX, offsetY float64) (*leapmuxv1.BrowserRect, error) {
	var model cdpdom.GetBoxModelResult
	if err := p.callOn(ctx, sessionID, cdpdom.CommandGetBoxModel, &cdpdom.GetBoxModelParams{BackendNodeID: backend}, &model); err != nil || model.Model == nil || len(model.Model.Border) < 8 {
		return nil, err
	}
	q := model.Model.Border
	minX, minY, maxX, maxY := q[0], q[1], q[0], q[1]
	for i := 0; i+1 < len(q); i += 2 {
		minX, maxX = min(minX, q[i]), max(maxX, q[i])
		minY, maxY = min(minY, q[i+1]), max(maxY, q[i+1])
	}
	return &leapmuxv1.BrowserRect{X: minX + offsetX, Y: minY + offsetY, Width: maxX - minX, Height: maxY - minY}, nil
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
	width := box.GetWidth() + 2*pickCropMargin
	height := box.GetHeight() + 2*pickCropMargin
	if width < 1 || height < 1 {
		return nil
	}
	// The capture renders each CSS px as deviceScale device pixels.
	p.s.mu.Lock()
	deviceScale := max(1, p.s.viewport.GetDeviceScaleFactor())
	p.s.mu.Unlock()
	scale := min(1, math.Sqrt(maxPickCropPixels/(width*height*deviceScale*deviceScale)))
	for range maxCropCaptures {
		var shot cdppage.CaptureScreenshotResult
		if err := p.call(ctx, cdppage.CommandCaptureScreenshot, &cdppage.CaptureScreenshotParams{
			Format: cdppage.CaptureScreenshotFormatPng,
			Clip:   &cdppage.Viewport{X: x + visual.PageX, Y: y + visual.PageY, Width: width, Height: height, Scale: scale},
		}, &shot); err != nil {
			return nil
		}
		if len(shot.Data) <= maxPickCropBytes {
			return shot.Data
		}
		scale *= math.Sqrt(float64(maxPickCropBytes)/float64(len(shot.Data))) * cropShrinkMargin
		if width*scale < 1 || height*scale < 1 {
			return nil
		}
	}
	return nil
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
			out = append(out, cloneConsoleEntry(entry))
		}
	}
	slices.Reverse(out)
	return out
}

// isAppPage reports whether the page is on an app origin, as the trust zones
// decide it (Session.isAppHost): only an app that the Worker itself serves
// gets its source read.
func (p *Page) isAppPage() bool {
	_, host := originOf(p.URL())
	return p.s.isAppHost(host)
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
	resolved, ok := resolveSourcePath(root, index, file, report.ProjectPath, func(abs string) bool {
		return line > 0 && confirmsSourceLine(abs, line, el)
	})
	if !ok {
		return nil
	}
	location := &leapmuxv1.BrowserSourceLocation{
		Framework: report.Framework,
		Component: report.Component,
		File:      resolved.rel,
		Line:      int32(max(line, 0)),
		Column:    int32(max(column, 0)),
	}
	if line > 0 {
		checked, approximate := checkSourceLine(resolved.abs, line, el)
		if checked != line {
			location.Column = 0
		}
		location.Line, location.Approximate = int32(checked), approximate
	}
	return location
}

type mappedFrame struct {
	file         string
	line, column int
}

// mapStackFrame maps a React 19 stack frame through the source map of the
// exact script that ran: the script whose URL, ?t= included, the frame names.
// Fetching the module again would return the newest transform, which maps a
// stale frame to nothing.
func (p *Page) mapStackFrame(ctx context.Context, sessionID, frameURL string, line, column int) (mappedFrame, bool) {
	consumer, ok := p.s.sourceMaps.mapperFor(ctx, frameURL, func(ctx context.Context) (*sourcemapConsumer, error) {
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
// does not stop the page, then disables it again.
func (p *Page) scriptSourceMapURL(ctx context.Context, sessionID, scriptURL string) (string, error) {
	events := p.proc.conn.Subscribe(sessionID)
	defer events.Close()
	enable, err := p.proc.conn.Start(sessionID, debugger.CommandEnable, &debugger.EnableParams{})
	if err != nil {
		return "", err
	}
	skip, err := p.proc.conn.Start(sessionID, debugger.CommandSetSkipAllPauses, &debugger.SetSkipAllPausesParams{Skip: true})
	if err != nil {
		return "", err
	}
	defer func() {
		_ = p.callOn(context.WithoutCancel(ctx), sessionID, debugger.CommandDisable, nil, nil)
	}()
	if err := enable.Wait(ctx, nil); err != nil {
		return "", err
	}
	if err := skip.Wait(ctx, nil); err != nil {
		return "", err
	}
	for {
		event, ok := events.TryNext()
		if !ok {
			return "", fmt.Errorf("no loaded script has the URL %s", scriptURL)
		}
		if event.Method != "Debugger.scriptParsed" {
			continue
		}
		var parsed debugger.EventScriptParsed
		if decodeErr := cdpconn.DecodeEvent(event, &parsed); decodeErr == nil && parsed.URL == scriptURL {
			return parsed.SourceMapURL, nil
		}
	}
}

// fetchThroughProxy fetches a URL through the session's egress proxy, at
// most 5 MB, as the page itself would reach it.
func (s *Session) fetchThroughProxy(ctx context.Context, target string) ([]byte, error) {
	proxy := s.Proxy()
	if proxy == nil {
		return nil, errSessionClosed
	}
	client := &http.Client{
		Timeout: pageCallTimeout,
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
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch %s: %s", target, resp.Status)
	}
	return readCapped(resp.Body)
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
		s.sources = newSourceIndex(root)
	}
	return s.sources
}
