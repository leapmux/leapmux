package browser

import (
	"context"
	"errors"
	"time"

	cdpdom "github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"

	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// Chromium sends an injected mouse event to the frame that its hit regions show
// at the point. The regions come from the last frame that the browser composed.
// After a scroll, they are older than the layout that the page reports, and an
// out-of-process iframe still has its place from before the scroll. A click can
// then go to another frame, even to another button there. The browser does not
// report it. So a pointer action on a page with such iframes checks where the
// pointer arrived.
const (
	// pointerRouteTimeout limits the tries of movePointer, and
	// pointerRouteInterval spaces them.
	pointerRouteTimeout  = 5 * time.Second
	pointerRouteInterval = 50 * time.Millisecond
)

// movePointer moves the mouse pointer to a point of the page viewport. On a page
// with out-of-process iframes, it repeats the move until the node that the
// layout shows at the point has the pointer.
func (p *Page) movePointer(ctx context.Context, at point, modifiers int64) error {
	move := func() error {
		return p.mouse(ctx, input.DispatchMouseEventTypeMouseMoved, at, input.MouseButtonNone, 0, 0, modifiers)
	}
	if !p.hasIframeSession() {
		return move()
	}
	clock := p.s.m.clock
	deadline := clock.Now().Add(pointerRouteTimeout)
	for {
		if err := p.composeFrames(ctx, at); err != nil {
			return err
		}
		if err := move(); err != nil {
			return err
		}
		arrived, err := p.pointerArrived(ctx, at)
		if err != nil || arrived {
			return err
		}
		if !clock.Now().Before(deadline) {
			return &ActionError{Message: "the pointer does not reach this point of the page: the browser sends it to another frame"}
		}
		if err := sleep(ctx, clock, pointerRouteInterval, "browser", "pointer-route"); err != nil {
			return err
		}
	}
}

// hasIframeSession reports whether the page has an out-of-process iframe, which
// is a CDP session of its own.
func (p *Page) hasIframeSession() bool {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	for _, child := range p.children {
		if child.kind == "iframe" {
			return true
		}
	}
	return false
}

// composedFramesExpr waits for three animation frames: the first frame commits
// the present layout, and the third starts only after the compositor has
// acknowledged that frame so its hit-test regions replace any earlier scroll
// position in the browser process. A hidden page can paint no frame, so the
// wait ends after 250 ms when hidden and after 2000 ms when visible (a loaded
// Windows runner can need longer than 250 ms for three frames).
const composedFramesExpr = `new Promise(r => { const t = setTimeout(() => r(false), document.visibilityState === 'hidden' ? 250 : 2000); requestAnimationFrame(() => requestAnimationFrame(() => requestAnimationFrame(() => { clearTimeout(t); r(true); }))); })`

// composeFrames waits until the page, and the frame that the layout shows at a
// point, composed their present layout. Frames reach the browser in order, so
// no frame from before a scroll can follow. A page without out-of-process
// iframes does not need it: the browser has only one frame to choose.
func (p *Page) composeFrames(ctx context.Context, at point) error {
	if !p.hasIframeSession() {
		return nil
	}
	target, _, err := p.pointerTarget(ctx, at, false)
	if err != nil && !unverifiable(err) {
		return err
	}
	sessions := []string{p.sessionID}
	if target != p.sessionID {
		sessions = append(sessions, target)
	}
	for _, sessionID := range sessions {
		err := p.callOn(ctx, sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{
			Expression:    composedFramesExpr,
			ReturnByValue: new(true),
			AwaitPromise:  new(true),
		}, nil)
		if err != nil && !unverifiable(err) {
			return err
		}
	}
	return nil
}

// hoveredFn reports whether the pointer is over the node. The pointer over the
// content of an iframe belongs to the iframe's own document, so an element that
// holds one gives no answer, and counts as hovered. A bare :hover cannot replace
// :is(:hover): in a document in quirks mode, it matches links only.
const hoveredFn = `function() {
	const e = this.nodeType === 1 ? this : this.parentElement || (this.parentNode && this.parentNode.host);
	return !e || /^(iframe|frame|fencedframe|object|embed)$/i.test(e.localName) || e.matches(':is(:hover)');
}`

// pointerArrived reports whether the node that the layout shows at a point has
// the pointer. It is false only when the browser sent the pointer elsewhere: a
// node that cannot answer, such as one that the move removed, counts as true.
func (p *Page) pointerArrived(ctx context.Context, at point) (bool, error) {
	sessionID, hit, err := p.pointerTarget(ctx, at, true)
	if err == nil {
		var contextID runtime.ExecutionContextID
		if contextID, err = p.elementContext(ctx, sessionID, hit.FrameID, false); err == nil {
			var arrived bool
			arrived, err = p.nodeHovered(ctx, sessionID, contextID, hit)
			if err == nil {
				return arrived, nil
			}
		}
	}
	if unverifiable(err) {
		return true, nil
	}
	return false, err
}

func (p *Page) nodeHovered(ctx context.Context, sessionID string, contextID runtime.ExecutionContextID, hit cdpdom.GetNodeForLocationResult) (bool, error) {
	var resolved cdpdom.ResolveNodeResult
	if err := p.callOn(ctx, sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: hit.BackendNodeID, ExecutionContextID: contextID}, &resolved); err != nil {
		return false, err
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return true, nil
	}
	node := &element{p: p, sessionID: sessionID, objectID: resolved.Object.ObjectID}
	defer node.release(ctx)
	var hovered bool
	if err := node.callOn(ctx, hoveredFn, &hovered); err != nil {
		return false, err
	}
	return hovered, nil
}

// unverifiable reports an error of the page's answer, not of the call: the point
// has no node, or the node or its document went away.
func unverifiable(err error) bool {
	var protocolErr *cdpconn.Error
	var actionErr *ActionError
	return errors.Is(err, errHitOutsideViewport) || errors.As(err, &protocolErr) || errors.As(err, &actionErr)
}
