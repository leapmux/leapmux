package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/go-json-experiment/json/jsontext"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// element is a DOM element that an action resolved, in the frame whose CDP
// session holds it.
type element struct {
	p         *Page
	sessionID string
	objectID  runtime.RemoteObjectID
	contextID runtime.ExecutionContextID
	// frameID is the frame whose document holds the element, as the browser
	// reported it: the ref's frame, the main frame of a selector's document,
	// or the frame of the node at a point.
	// Empty where no caller needs it.
	frameID cdp.FrameID
}

// point is a position in CSS px of the page viewport.
type point struct{ x, y float64 }

// resolve finds the element or the point that a locator gives.
func (p *Page) resolve(ctx context.Context, loc *leapmuxv1.BrowserLocator, pageWorld bool) (*element, *point, error) {
	switch l := loc.GetLocator().(type) {
	case *leapmuxv1.BrowserLocator_Ref:
		e, err := p.resolveRefInWorld(ctx, l.Ref, pageWorld)
		return e, nil, err
	case *leapmuxv1.BrowserLocator_Selector:
		e, err := p.resolveSelector(ctx, l.Selector, pageWorld)
		return e, nil, err
	case *leapmuxv1.BrowserLocator_Point:
		return nil, &point{l.Point.GetX(), l.Point.GetY()}, nil
	default:
		return nil, nil, &ArgumentError{Message: "the action needs an element: a ref, --selector, or --at x,y"}
	}
}

// resolveElement resolves a locator that must give an element.
func (p *Page) resolveElement(ctx context.Context, loc *leapmuxv1.BrowserLocator) (*element, error) {
	return p.resolveElementInWorld(ctx, loc, false)
}

func (p *Page) resolveElementInWorld(ctx context.Context, loc *leapmuxv1.BrowserLocator, pageWorld bool) (*element, error) {
	e, pt, err := p.resolve(ctx, loc, pageWorld)
	if err != nil {
		return nil, err
	}
	if pt != nil {
		return p.elementAt(ctx, *pt, pageWorld)
	}
	return e, nil
}

func (p *Page) resolveRef(ctx context.Context, ref string) (*element, error) {
	return p.resolveRefInWorld(ctx, ref, false)
}

func (p *Page) resolveRefInWorld(ctx context.Context, ref string, pageWorld bool) (*element, error) {
	node, err := p.s.refs.Resolve(ref)
	if err != nil {
		return nil, err
	}
	if node.PageID != p.id {
		return nil, &NotFoundError{Message: fmt.Sprintf("%s is on page %s, not on page %s", strings.TrimPrefix(ref, "@"), node.PageID, p.id)}
	}
	contextID, err := p.elementContext(ctx, node.SessionID, node.FrameID, pageWorld)
	if err != nil {
		return nil, err
	}
	var resolved cdpdom.ResolveNodeResult
	err = p.callOn(ctx, node.SessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{
		BackendNodeID: node.BackendNodeID, ExecutionContextID: contextID,
	}, &resolved)
	if err != nil && !cdpErrorIs(err, "No node with given id found") {
		return nil, err
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return nil, fmt.Errorf("%s: %w", strings.TrimPrefix(ref, "@"), ErrStaleRef)
	}
	return &element{p: p, sessionID: node.SessionID, objectID: resolved.Object.ObjectID, contextID: contextID, frameID: node.FrameID}, nil
}

func (p *Page) resolveSelector(ctx context.Context, selector string, pageWorld bool) (*element, error) {
	frameID := p.mainFrame()
	quoted, _ := json.Marshal(selector)
	expression := "document.querySelector(" + string(quoted) + ")"
	var contextID runtime.ExecutionContextID
	var result runtime.EvaluateResult
	for attempt := 0; ; attempt++ {
		var cached *world
		if !pageWorld {
			var err error
			contextID, err = p.isolatedContext(ctx)
			if err != nil {
				return nil, err
			}
			key := worldKey{p.sessionID, contextID}
			p.s.mu.Lock()
			cached = p.worlds[key]
			p.s.mu.Unlock()
		}
		err := p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{
			Expression: expression, ContextID: contextID,
		}, &result)
		var browserErr *cdpconn.Error
		if !pageWorld && errors.As(err, &browserErr) && strings.Contains(browserErr.Message, "context") && attempt == 0 {
			if cached != nil {
				p.forgetWorld(cached)
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		break
	}
	if result.ExceptionDetails != nil {
		return nil, &ArgumentError{Message: fmt.Sprintf("the selector %s is not valid: %s", selector, exceptionText(result.ExceptionDetails))}
	}
	if result.Result == nil || result.Result.ObjectID == "" {
		return nil, &NotFoundError{Message: fmt.Sprintf("no element of the page matches the selector %s", selector)}
	}
	// document.querySelector searches the main frame's document, and a
	// document of another origin is out of its reach.
	return &element{p: p, sessionID: p.sessionID, objectID: result.Result.ObjectID, contextID: contextID, frameID: frameID}, nil
}

// mainFrame is the page's main frame, as the page's events recorded it.
func (p *Page) mainFrame() cdp.FrameID {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.mainFrameID
}

// elementAt is the element at a point of the page viewport: the node that
// the browser's hit test finds there, through the frames of the page's own
// process. Over an out-of-process iframe it is the iframe element itself.
func (p *Page) elementAt(ctx context.Context, pt point, pageWorld bool) (*element, error) {
	hit, err := p.nodeAtViewportPoint(ctx, p.sessionID, int64(pt.x), int64(pt.y))
	if err != nil {
		if hitOutsidePage(err) {
			return nil, &NotFoundError{Message: fmt.Sprintf("no element is at %g,%g", pt.x, pt.y)}
		}
		return nil, err
	}
	frameID := hit.FrameID
	if frameID == "" {
		frameID = p.mainFrame()
	}
	contextID, err := p.elementContext(ctx, p.sessionID, frameID, pageWorld)
	if err != nil {
		return nil, err
	}
	var resolved cdpdom.ResolveNodeResult
	if err := p.call(ctx, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{
		BackendNodeID: hit.BackendNodeID, ExecutionContextID: contextID,
	}, &resolved); err != nil {
		return nil, err
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return nil, &NotFoundError{Message: fmt.Sprintf("no element is at %g,%g", pt.x, pt.y)}
	}
	return &element{p: p, sessionID: p.sessionID, objectID: resolved.Object.ObjectID, contextID: contextID, frameID: frameID}, nil
}

func (p *Page) elementContext(ctx context.Context, sessionID string, frameID cdp.FrameID, pageWorld bool) (runtime.ExecutionContextID, error) {
	if pageWorld {
		return 0, nil
	}
	if frameID == "" && sessionID == p.sessionID {
		return p.isolatedContext(ctx)
	}
	if id, err := p.worldContext(ctx, sessionID, frameID); err == nil {
		return id, nil
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return 0, &ActionError{Message: "the element's isolated frame context is unavailable"}
}

// callFunctionOnParams mirrors runtime.CallFunctionOnParams while using
// omitzero on CallArgument.Value so empty JSON values ([], {}, "", null) are
// sent as literal arguments rather than omitted as undefined by json/v2's
// omitempty.
type callFunctionOnParams struct {
	FunctionDeclaration string                 `json:"functionDeclaration"`
	ObjectID            runtime.RemoteObjectID `json:"objectId,omitzero"`
	Arguments           []callFunctionArg      `json:"arguments,omitzero"`
	ReturnByValue       bool                   `json:"returnByValue,omitzero"`
	AwaitPromise        bool                   `json:"awaitPromise,omitzero"`
}

type callFunctionArg struct {
	Value               jsontext.Value              `json:"value,omitzero"`
	UnserializableValue runtime.UnserializableValue `json:"unserializableValue,omitzero"`
	ObjectID            runtime.RemoteObjectID      `json:"objectId,omitzero"`
}

// callOn runs a function with the element as `this` and decodes its JSON
// result into out.
func (e *element) callOn(ctx context.Context, fn string, out any, args ...*runtime.CallArgument) error {
	encodedArgs := make([]callFunctionArg, len(args))
	for i, arg := range args {
		if arg != nil {
			encodedArgs[i] = callFunctionArg{
				Value:               arg.Value,
				UnserializableValue: arg.UnserializableValue,
				ObjectID:            arg.ObjectID,
			}
		}
	}
	var result runtime.CallFunctionOnResult
	if err := e.p.callOn(ctx, e.sessionID, runtime.CommandCallFunctionOn, &callFunctionOnParams{
		FunctionDeclaration: fn,
		ObjectID:            e.objectID,
		Arguments:           encodedArgs,
		ReturnByValue:       true,
		AwaitPromise:        true,
	}, &result); err != nil {
		return err
	}
	if result.ExceptionDetails != nil {
		return &ActionError{Message: exceptionText(result.ExceptionDetails)}
	}
	if out == nil || result.Result == nil || len(result.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(result.Result.Value, out)
}

func jsonArg(v any) *runtime.CallArgument {
	raw, _ := json.Marshal(v)
	return &runtime.CallArgument{Value: raw}
}

func (e *element) setFileInputFiles(ctx context.Context, paths []string) error {
	return e.p.callOn(ctx, e.sessionID, cdpdom.CommandSetFileInputFiles, &cdpdom.SetFileInputFilesParams{Files: paths, ObjectID: e.objectID}, nil)
}

// box is the bounding box of the element's content quads, in the page viewport.
func (e *element) box(ctx context.Context) (*leapmuxv1.BrowserRect, error) {
	rect, _, err := e.boxWithPlacements(ctx)
	return rect, err
}

func (e *element) boxWithPlacements(ctx context.Context) (*leapmuxv1.BrowserRect, []iframePlacement, error) {
	var quads cdpdom.GetContentQuadsResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandGetContentQuads, &cdpdom.GetContentQuadsParams{ObjectID: e.objectID}, &quads); err != nil {
		return nil, nil, err
	}
	rect := quadsRect(quads.Quads)
	if rect == nil || rect.GetWidth() < 1 || rect.GetHeight() < 1 {
		return nil, nil, nil
	}
	placements, err := e.p.iframePlacements(ctx, e.sessionID, e.frameID, false)
	if err != nil {
		return nil, nil, err
	}
	return placeRect(rect, placements), placements, nil
}

func cdpErrorIs(err error, message string) bool {
	var protocolErr *cdpconn.Error
	return errors.As(err, &protocolErr) && protocolErr.Message == message
}

func sameBox(a, b *leapmuxv1.BrowserRect) bool {
	const tolerance = 0.5
	return math.Abs(a.GetX()-b.GetX()) < tolerance && math.Abs(a.GetY()-b.GetY()) < tolerance &&
		math.Abs(a.GetWidth()-b.GetWidth()) < tolerance && math.Abs(a.GetHeight()-b.GetHeight()) < tolerance
}

// compositorSyncExpr waits for two animation frames so Chromium commits any
// post-scroll layout and publishes updated OOPIF hit-test regions to Viz, with
// a 250ms timeout fallback so a throttled hidden tab cannot stall.
const compositorSyncExpr = `new Promise(r => { const t = setTimeout(() => r(false), 250); requestAnimationFrame(() => requestAnimationFrame(() => { clearTimeout(t); r(true); })); })`

// scrollIntoView scrolls the element into the viewport, and reports an
// element that has no layout box.
func (e *element) scrollIntoView(ctx context.Context) error {
	err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandScrollIntoViewIfNeeded, &cdpdom.ScrollIntoViewIfNeededParams{ObjectID: e.objectID}, nil)
	if cdpErrorIs(err, "Node does not have a layout object") {
		// Chromium answers "Node does not have a layout object" for an
		// element that display:none or a detached tree hides.
		return &ActionError{Message: "the element is not rendered: it has no layout box"}
	}
	if err != nil {
		return err
	}
	if e.sessionID != e.p.sessionID {
		// Scrolling an out-of-process iframe updates parent layout asynchronously
		// and Viz routes pointer input using the last committed HitTestRegionList.
		// DOM.getNodeForLocation reads the layout tree, so it can already name the
		// element while the pointer event still hits the pre-scroll region. Two
		// animation frames ask the renderers to flush, and that wait gives up
		// after 250ms when no frame was painted. A screenshot asks the browser
		// process for a composite and returns only after the list is the one the
		// next pointer event uses.
		if err := e.p.syncFrameCompositor(ctx, e.sessionID); err != nil {
			return err
		}
		if err := e.p.syncFrameCompositor(ctx, e.p.sessionID); err != nil {
			return err
		}
		if err := e.p.commitPointerHitRegions(ctx); err != nil {
			return err
		}
	}
	return nil
}

// commitPointerHitRegions waits until the browser process has activated a
// compositor frame, which publishes the OOPIF hit-test regions Viz uses for
// Input.dispatchMouseEvent.
func (p *Page) commitPointerHitRegions(ctx context.Context) error {
	resume, err := p.pauseScreencastForCrop(ctx)
	if err != nil {
		return err
	}
	defer resume()
	return p.call(ctx, cdppage.CommandCaptureScreenshot, &cdppage.CaptureScreenshotParams{
		Format:  cdppage.CaptureScreenshotFormatJpeg,
		Quality: ptrconv.Ptr(int64(1)),
		Clip:    &cdppage.Viewport{X: 0, Y: 0, Width: 1, Height: 1, Scale: 1},
	}, new(cdppage.CaptureScreenshotResult))
}

func (p *Page) syncFrameCompositor(ctx context.Context, sessionID string) error {
	return p.callOn(ctx, sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{
		Expression:    compositorSyncExpr,
		ReturnByValue: ptrconv.Ptr(true),
		AwaitPromise:  ptrconv.Ptr(true),
	}, nil)
}

// ---- DOM JavaScript helpers ------------------------------------------------

// containsFn reports whether the argument is the element or inside it,
// across shadow roots.
const containsFn = `function(n) {
	for (let x = n; x; x = x.parentNode || x.host) {
		if (x === this) return true;
	}
	return false;
}`

// elementDisabledJS checks native :disabled state and shadow-piercing
// [aria-disabled] ancestry.
const elementDisabledJS = `function isDisabled(element) {
	if (!element || element.nodeType !== 1) return false;
	if (element.matches(':disabled')) return true;
	for (let cur = element; cur && cur.nodeType === 1; cur = cur.parentElement || (cur.getRootNode && cur.getRootNode().host) || null) {
		if (cur.hasAttribute('aria-disabled')) {
			return cur.getAttribute('aria-disabled') === 'true';
		}
	}
	return false;
}`

const disabledFn = `function() {
	` + elementDisabledJS + `
	return isDisabled(this);
}`

// describeFn identifies a node by its tag, id, classes, and the start
// of its text.
const describeFn = `function() {
	const e = this.nodeType === 1 ? this : this.parentElement;
	if (!e) return 'a text node';
	let s = '<' + e.tagName.toLowerCase();
	const id = (e.getAttribute && e.getAttribute('id')) || '';
	if (id) s += ' id="' + id + '"';
	const cls = ((e.getAttribute ? e.getAttribute('class') : (typeof e.className === 'string' ? e.className : '')) || '').trim();
	if (cls) s += ' class="' + cls + '"';
	s += '>';
	const raw = (e.innerText || '').trim().replace(/\s+/g, ' ');
	const text = raw.length <= 40 ? raw : raw.slice(0, (raw.charCodeAt(39) & 0xFC00) === 0xD800 ? 39 : 40);
	return text ? s + ' "' + text + '"' : s;
}`

// editableFn reports why an element takes no text, or "ok".
const editableFn = `function() {
	` + elementDisabledJS + `
	const e = this;
	if (e.nodeType !== 1) return 'not-element';
	if (e.isContentEditable) return isDisabled(e) ? 'disabled' : 'ok';
	const tag = (e.tagName || '').toLowerCase();
	if (tag === 'select') return 'select';
	if (tag !== 'input' && tag !== 'textarea') return 'not-editable';
	if (tag === 'input') {
		const t = (e.type || 'text').toLowerCase();
		if (['checkbox', 'radio', 'file', 'submit', 'button', 'reset', 'image', 'range', 'color', 'hidden'].includes(t)) return 'type:' + t;
	}
	if (isDisabled(e)) return 'disabled';
	if (e.readOnly) return 'readonly';
	return 'ok';
}`

// selectContentFn selects the element's whole content, so inserted text
// replaces it.
const selectContentFn = `function() {
	const tag = (this.tagName || '').toLowerCase();
	if ((tag === 'input' || tag === 'textarea') && typeof this.select === 'function') {
		this.select();
		return;
	}
	const range = this.ownerDocument.createRange();
	range.selectNodeContents(this);
	const selection = this.ownerDocument.getSelection();
	selection.removeAllRanges();
	selection.addRange(range);
}`

func editableRefusal(state string) error {
	switch {
	case state == "ok":
		return nil
	case state == "select":
		return &ActionError{Message: "the element is a <select>; use `leapmux browser select`"}
	case state == "disabled":
		return &ActionError{Message: "the element is disabled"}
	case state == "readonly":
		return &ActionError{Message: "the element is read-only"}
	case strings.HasPrefix(state, "type:"):
		return &ActionError{Message: fmt.Sprintf("the element is an <input type=%s>, which takes no text", strings.TrimPrefix(state, "type:"))}
	default:
		return &ActionError{Message: "the element takes no text: it is not an input, a textarea, or editable content"}
	}
}

// selectFn sets the options of a <select> either by 0-based DOM option index
// (byIndex=true, used for popup answers so duplicate option values never clash)
// or by value/label/trimmed text (byIndex=false, used for agent select actions),
// then dispatches input and change. When popupID is non-empty, it checks and
// marks the popup lifecycle atomically before firing change handlers.
const selectFn = `function(targets, byIndex, popupID) {
	` + elementDisabledJS + `
	if (popupID) {
		const status = globalThis.__leapmuxPopupStatus(popupID, this);
		if (status === 'answered') return {};
		if (status !== 'open') return {error: 'popup-gone'};
	}
	if ((this.tagName || '').toLowerCase() !== 'select') return {error: 'not-select'};
	if (isDisabled(this)) return {error: 'disabled'};
	const options = Array.from(this.options);
	const matched = new Set();
	const missing = [];
	const wanted = Array.isArray(targets) ? targets : [];
	if (byIndex) {
		for (const idx of wanted) {
			if (!Number.isInteger(idx) || idx < 0 || idx >= options.length) {
				missing.push(String(idx));
				continue;
			}
			const option = options[idx];
			if (isDisabled(option)) return {error: 'option-disabled', missing: [option.label || option.value || String(idx)]};
			matched.add(option);
		}
	} else {
		const matches = new Map();
		for (const option of options) {
			for (const key of [option.value, option.label, option.text.trim()]) {
				if (!matches.has(key)) matches.set(key, option);
			}
		}
		for (const v of wanted) {
			const option = matches.get(v);
			if (!option) {
				missing.push(v);
				continue;
			}
			if (isDisabled(option)) return {error: 'option-disabled', missing: [v]};
			matched.add(option);
		}
	}
	if (missing.length) return {error: 'no-match', missing, options: options.map(o => ({value: o.value, label: o.label}))};
	if (!this.multiple && matched.size > 1) return {error: 'single'};
	if (popupID) globalThis.__leapmuxMarkPopupAnswered(popupID);
	for (const o of options) o.selected = matched.has(o);
	this.dispatchEvent(new Event('input', {bubbles: true}));
	this.dispatchEvent(new Event('change', {bubbles: true}));
	return {};
}`

type selectOutcome struct {
	Error   string   `json:"error"`
	Missing []string `json:"missing"`
	Options []struct {
		Value string `json:"value"`
		Label string `json:"label"`
	} `json:"options"`
}

// selectValues sets the options of a <select> by value or label.
func (e *element) selectValues(ctx context.Context, values []string) error {
	if values == nil {
		values = []string{}
	}
	return e.runSelect(ctx, jsonArg(values), false, "")
}

// selectIndices sets the options of a <select> popup by 0-based DOM option index.
func (e *element) selectIndices(ctx context.Context, indices []int32, popupID string) error {
	if indices == nil {
		indices = []int32{}
	}
	return e.runSelect(ctx, jsonArg(indices), true, popupID)
}

func (e *element) runSelect(ctx context.Context, targets *runtime.CallArgument, byIndex bool, popupID string) error {
	var out selectOutcome
	args := []*runtime.CallArgument{targets, jsonArg(byIndex)}
	if popupID != "" {
		args = append(args, jsonArg(popupID))
	}
	if err := e.callOn(ctx, selectFn, &out, args...); err != nil {
		return err
	}
	switch out.Error {
	case "":
		return nil
	case "not-select":
		return &ActionError{Message: "the element is not a <select>; click it and pick an option instead"}
	case "disabled":
		return &ActionError{Message: "the <select> is disabled"}
	case "option-disabled":
		return &ActionError{Message: fmt.Sprintf("the option %s is disabled", quoteList(out.Missing))}
	case "popup-gone":
		return &NotFoundError{Message: "the <select> popup is no longer open"}
	case "single":
		return &ActionError{Message: "the <select> takes one option, and the values match more than one"}
	default:
		var options []string
		for _, o := range out.Options {
			if o.Label == o.Value {
				options = append(options, fmt.Sprintf("%q", o.Value))
			} else {
				options = append(options, fmt.Sprintf("%q (value %q)", o.Label, o.Value))
			}
		}
		return &ActionError{Message: fmt.Sprintf("no option matches %s; the options are %s", quoteList(out.Missing), strings.Join(options, ", "))}
	}
}

func quoteList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(quoted, ", ")
}

// checkStateFn reports whether the element is checkable and reads its state.
const checkStateFn = `function() {
	if ((this.tagName || '').toLowerCase() === 'input' && (this.type === 'checkbox' || this.type === 'radio')) return {checkable: true, checked: this.checked, mixed: this.indeterminate === true, radio: this.type === 'radio'};
	const role = this.getAttribute && this.getAttribute('role');
	if (['checkbox', 'switch', 'radio', 'menuitemcheckbox', 'menuitemradio'].includes(role)) {
		const aria = this.getAttribute('aria-checked');
		return {checkable: true, checked: aria === 'true', mixed: aria === 'mixed', radio: role === 'radio' || role === 'menuitemradio'};
	}
	return {checkable: false};
}`

type checkState struct {
	Checkable bool `json:"checkable"`
	Checked   bool `json:"checked"`
	Mixed     bool `json:"mixed"`
	Radio     bool `json:"radio"`
}

// fileInputFn reports whether the element is a file input, whether it takes
// several files, and whether it is disabled (native or shadow-piercing ARIA).
const fileInputFn = `function() {
	` + elementDisabledJS + `
	return {file: (this.tagName || '').toLowerCase() === 'input' && this.type === 'file', multiple: !!this.multiple, disabled: isDisabled(this)};
}`

// ---- Actionability & hit-testing -------------------------------------------

// actionablePoint runs the checks of a pointer action and returns the point
// to act at together with the iframe placements captured during the final
// hit-test: the element scrolled into view, a box that holds still across
// two reads 50 ms apart, the element itself at its center, and not
// disabled. It retries every 100 ms for up to 5 s, and its error reports the
// last failed check.
func (e *element) actionablePoint(ctx context.Context) (point, []iframePlacement, error) {
	clock := e.p.s.m.clock
	deadline := clock.Now().Add(actionabilityTimeout)
	var last string
	for {
		pt, placements, reason, err := e.checkActionable(ctx)
		if err != nil {
			return point{}, nil, err
		}
		if reason == "" {
			return pt, placements, nil
		}
		last = reason
		if !clock.Now().Before(deadline) {
			return point{}, nil, &ActionError{Message: "the element is not actionable: " + last}
		}
		if err := sleep(ctx, clock, actionabilityInterval, "browser", "actionability"); err != nil {
			return point{}, nil, err
		}
	}
}

// checkActionable runs one round of the checks. A failed check returns its
// reason; err is for a failure that a retry cannot fix.
func (e *element) checkActionable(ctx context.Context) (point, []iframePlacement, string, error) {
	if err := e.scrollIntoView(ctx); err != nil {
		var action *ActionError
		if errors.As(err, &action) {
			return point{}, nil, "it is not rendered", nil
		}
		return point{}, nil, "", err
	}
	first, err := e.box(ctx)
	if err != nil {
		return point{}, nil, "", err
	}
	if first == nil {
		return point{}, nil, "it has no size", nil
	}
	if err := sleep(ctx, e.p.s.m.clock, stableBoxDelay, "browser", "stable-box"); err != nil {
		return point{}, nil, "", err
	}
	second, placements, err := e.boxWithPlacements(ctx)
	if err != nil {
		return point{}, nil, "", err
	}
	if second == nil {
		return point{}, nil, "it has no size", nil
	}
	if !sameBox(first, second) {
		return point{}, nil, "it is still moving", nil
	}
	var disabled bool
	if err := e.callOn(ctx, disabledFn, &disabled); err != nil {
		return point{}, nil, "", err
	}
	if disabled {
		return point{}, nil, "it is disabled", nil
	}
	center := point{second.GetX() + second.GetWidth()/2, second.GetY() + second.GetHeight()/2}
	covering, err := e.pointerObstructionWithPlacements(ctx, center, placements)
	if err != nil {
		return point{}, nil, "", err
	}
	if covering != "" {
		return point{}, nil, "it is covered by " + covering, nil
	}
	return center, placements, "", nil
}

func (e *element) pointerObstruction(ctx context.Context, at point) (string, error) {
	placements, err := e.p.iframePlacements(ctx, e.sessionID, e.frameID, false)
	if err != nil {
		return "", err
	}
	return e.pointerObstructionWithPlacements(ctx, at, placements)
}

func (e *element) pointerObstructionWithPlacements(ctx context.Context, at point, placements []iframePlacement) (string, error) {
	for i := len(placements) - 1; i >= 0; i-- {
		placement := placements[i]
		hit, err := e.p.nodeAtViewportPoint(ctx, placement.parentSession, int64(math.Round(at.x)), int64(math.Round(at.y)))
		if err != nil {
			if hitOutsidePage(err) {
				return "something outside the page", nil
			}
			return "", err
		}
		if hit.BackendNodeID != placement.owner {
			return "an element in a parent frame", nil
		}
		at = placement.fromParent(at)
	}
	return e.coveringNode(ctx, at)
}

var errHitOutsideViewport = errors.New("the point is outside the viewport")

func hitOutsidePage(err error) bool {
	return errors.Is(err, errHitOutsideViewport) || cdpErrorIs(err, "No node found at given location")
}

const maxPointerIframeDepth = 8

// pointerTarget follows out-of-process iframes to the session under the
// pointer. The picker needs only the session, so it skips the final iframe
// transform and hit test. A touch needs the node in that session too.
func (p *Page) pointerTarget(ctx context.Context, pt point, needNode bool) (string, cdpdom.GetNodeForLocationResult, error) {
	p.s.mu.Lock()
	var childByFrame map[cdp.FrameID]string
	var hasChildIframe map[string]bool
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
	p.s.mu.Unlock()
	target := p.sessionID
	visited := map[string]bool{target: true}
	for {
		if !needNode && (!hasChildIframe[target] || len(visited) > maxPointerIframeDepth) {
			return target, cdpdom.GetNodeForLocationResult{}, nil
		}
		hit, err := p.nodeAtViewportPoint(ctx, target, int64(math.Round(pt.x)), int64(math.Round(pt.y)))
		if err != nil || !hasChildIframe[target] || len(visited) > maxPointerIframeDepth {
			return target, hit, err
		}
		var desc cdpdom.DescribeNodeResult
		err = p.callOn(ctx, target, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{BackendNodeID: hit.BackendNodeID}, &desc)
		if err != nil || desc.Node == nil {
			return target, hit, err
		}
		child := childByFrame[desc.Node.FrameID]
		if child == "" || visited[child] {
			return target, hit, nil
		}
		if !needNode && !hasChildIframe[child] {
			return child, cdpdom.GetNodeForLocationResult{}, nil
		}
		placement, err := p.readIframePlacement(ctx, target, desc.Node.FrameID)
		if err != nil {
			return child, cdpdom.GetNodeForLocationResult{}, err
		}
		pt = placement.fromParent(pt)
		target = child
		visited[child] = true
	}
}

// nodeAtViewportPoint converts the point used by Input.dispatchMouseEvent
// into document coordinates for DOM.getNodeForLocation.
func (p *Page) nodeAtViewportPoint(ctx context.Context, sessionID string, x, y int64) (cdpdom.GetNodeForLocationResult, error) {
	var hit cdpdom.GetNodeForLocationResult
	var metrics cdppage.GetLayoutMetricsResult
	if err := p.callOn(ctx, sessionID, cdppage.CommandGetLayoutMetrics, nil, &metrics); err != nil {
		return hit, err
	}
	if viewport := metrics.CSSLayoutViewport; viewport != nil {
		if x < 0 || y < 0 || x >= viewport.ClientWidth || y >= viewport.ClientHeight {
			return hit, errHitOutsideViewport
		}
		x += viewport.PageX
		y += viewport.PageY
	}
	err := p.callOn(ctx, sessionID, cdpdom.CommandGetNodeForLocation, &cdpdom.GetNodeForLocationParams{
		X: x, Y: y, IncludeUserAgentShadowDOM: ptrconv.Ptr(true),
	}, &hit)
	return hit, err
}

// coveringNode hit-tests a point of the element's own frame and describes the
// node there when it is not the element or inside it.
func (e *element) coveringNode(ctx context.Context, local point) (string, error) {
	hit, err := e.p.nodeAtViewportPoint(ctx, e.sessionID, int64(math.Round(local.x)), int64(math.Round(local.y)))
	if err != nil {
		if hitOutsidePage(err) {
			return "something outside the page", nil
		}
		return "", err
	}
	if hit.FrameID != "" && e.frameID != "" && hit.FrameID != e.frameID {
		return e.coveringCrossFrameNode(ctx, hit)
	}
	var resolved cdpdom.ResolveNodeResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: hit.BackendNodeID, ExecutionContextID: e.contextID}, &resolved); err != nil {
		return "", err
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return "an element that could not be resolved", nil
	}
	if resolved.Object.ObjectID == e.objectID {
		return "", nil
	}
	defer e.releaseObject(ctx, resolved.Object.ObjectID)
	var inside bool
	if err := e.callOn(ctx, containsFn, &inside, &runtime.CallArgument{ObjectID: resolved.Object.ObjectID}); err != nil {
		return "", err
	}
	if inside {
		return "", nil
	}
	cover := &element{p: e.p, sessionID: e.sessionID, objectID: resolved.Object.ObjectID}
	var name string
	if err := cover.callOn(ctx, describeFn, &name); err != nil {
		return "another element", nil
	}
	return name, nil
}

// coveringCrossFrameNode handles a hit test that landed in a different
// same-process frame than e. If e is (or contains) the <iframe> owning
// hit.FrameID, the hit is inside e; otherwise it resolves hit.BackendNodeID in
// hit.FrameID's isolated world and describes it without crossing worlds.
func (e *element) coveringCrossFrameNode(ctx context.Context, hit cdpdom.GetNodeForLocationResult) (string, error) {
	var owner cdpdom.GetFrameOwnerResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandGetFrameOwner, &cdpdom.GetFrameOwnerParams{FrameID: hit.FrameID}, &owner); err == nil && owner.BackendNodeID != 0 {
		var ownerResolved cdpdom.ResolveNodeResult
		if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{
			BackendNodeID: owner.BackendNodeID, ExecutionContextID: e.contextID,
		}, &ownerResolved); err == nil && ownerResolved.Object != nil && ownerResolved.Object.ObjectID != "" {
			if ownerResolved.Object.ObjectID == e.objectID {
				return "", nil
			}
			var inside bool
			err := e.callOn(ctx, containsFn, &inside, &runtime.CallArgument{ObjectID: ownerResolved.Object.ObjectID})
			e.releaseObject(ctx, ownerResolved.Object.ObjectID)
			if err == nil && inside {
				return "", nil
			}
		}
	}
	coverCtx, err := e.p.elementContext(ctx, e.sessionID, hit.FrameID, false)
	if err != nil {
		return "an element in another frame", nil
	}
	var resolved cdpdom.ResolveNodeResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{
		BackendNodeID: hit.BackendNodeID, ExecutionContextID: coverCtx,
	}, &resolved); err != nil || resolved.Object == nil || resolved.Object.ObjectID == "" {
		return "an element in another frame", nil
	}
	defer e.releaseObject(ctx, resolved.Object.ObjectID)
	cover := &element{p: e.p, sessionID: e.sessionID, objectID: resolved.Object.ObjectID}
	var name string
	if err := cover.callOn(ctx, describeFn, &name); err != nil || name == "" {
		return "an element in another frame", nil
	}
	return name, nil
}

func (e *element) verifyPointerTarget(ctx context.Context, at point) error {
	covering, err := e.pointerObstruction(ctx, at)
	if err != nil {
		return err
	}
	if covering != "" {
		return &ActionError{Message: "the element is covered by " + covering}
	}
	return nil
}

func (e *element) verifyPointerTargetWithPlacements(ctx context.Context, at point, placements []iframePlacement) error {
	covering, err := e.pointerObstructionWithPlacements(ctx, at, placements)
	if err != nil {
		return err
	}
	if covering != "" {
		return &ActionError{Message: "the element is covered by " + covering}
	}
	return nil
}

// focus scrolls the element into view and focuses it.
func (e *element) focus(ctx context.Context) error {
	if err := e.scrollIntoView(ctx); err != nil {
		return err
	}
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandFocus, &cdpdom.FocusParams{ObjectID: e.objectID}, nil); err != nil {
		if cdpErrorIs(err, "Element is not focusable") {
			return &ActionError{Message: "the element cannot take the focus"}
		}
		return fmt.Errorf("focus the element: %w", err)
	}
	return nil
}

func (e *element) releaseObject(ctx context.Context, objectID runtime.RemoteObjectID) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
	defer cancel()
	_ = e.p.callOn(releaseCtx, e.sessionID, runtime.CommandReleaseObject, &runtime.ReleaseObjectParams{ObjectID: objectID}, nil)
}

func (e *element) release(ctx context.Context) {
	e.releaseObject(ctx, e.objectID)
}
