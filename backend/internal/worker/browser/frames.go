package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"

	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"golang.org/x/sync/errgroup"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/ptrconv"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// frameReadConcurrency limits simultaneous requests for independent frame data.
const frameReadConcurrency = 8

// pageFrames is the frame tree of a page at one read: the frames of the
// page's own session, and the frames of each out-of-process iframe through
// that iframe's session. The browser reports each frame's document, so the
// read is what the page holds at that moment, not what the page's events said
// earlier.
type pageFrames struct {
	main cdp.FrameID
	byID map[cdp.FrameID]*pageFrame
}

// pageFrame is one frame of a page: the session and the document that hold
// it, its parent, and the origin of its document.
type pageFrame struct {
	ref           NodeRef
	parentID      cdp.FrameID
	origin        string
	host          string
	isSessionRoot bool
}

// iframeSessions returns the CDP session IDs of the page's attached
// out-of-process iframe children.
func (p *Page) iframeSessions() []string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	var iframes []string
	for sessionID, child := range p.children {
		if child.kind == "iframe" {
			iframes = append(iframes, sessionID)
		}
	}
	return iframes
}

// readFrames reads the frame tree of the page and of each of its
// out-of-process iframes.
func (p *Page) readFrames(ctx context.Context) (*pageFrames, error) {
	var tree cdppage.GetFrameTreeResult
	if err := p.call(ctx, cdppage.CommandGetFrameTree, nil, &tree); err != nil {
		return nil, fmt.Errorf("read the page's frames: %w", err)
	}
	if tree.FrameTree == nil || tree.FrameTree.Frame == nil {
		return nil, fmt.Errorf("the page has no frame")
	}
	frames := &pageFrames{main: tree.FrameTree.Frame.ID, byID: map[cdp.FrameID]*pageFrame{}}
	frames.index(p.id, tree.FrameTree, p.sessionID, "")
	iframes := p.iframeSessions()
	trees := make([]*cdppage.FrameTree, len(iframes))
	var reads errgroup.Group
	reads.SetLimit(frameReadConcurrency)
	for i, sessionID := range iframes {
		reads.Go(func() error {
			var result cdppage.GetFrameTreeResult
			if err := p.callOn(ctx, sessionID, cdppage.CommandGetFrameTree, nil, &result); err == nil {
				trees[i] = result.FrameTree
			}
			return nil
		})
	}
	if err := reads.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for i, tree := range trees {
		if tree == nil {
			// A frame that detaches during the read is gone: what it held
			// cannot take an action either.
			continue
		}
		frames.index(p.id, tree, iframes[i], "")
	}
	return frames, nil
}

// index records a frame tree that one session reports. An out-of-process
// iframe's own session holds its document, so its report replaces what the
// session of its parent knows of the frame; the frame keeps the parent that
// either report gives.
func (f *pageFrames) index(pageID string, tree *cdppage.FrameTree, sessionID string, parent cdp.FrameID) {
	if tree.Frame == nil {
		return
	}
	frame := tree.Frame
	parentID := frame.ParentID
	if parentID == "" {
		parentID = parent
	}
	if known := f.byID[frame.ID]; parentID == "" && known != nil {
		parentID = known.parentID
	}
	origin, host := frameOrigin(frame)
	indexed := &pageFrame{
		ref:           NodeRef{PageID: pageID, SessionID: sessionID, FrameID: frame.ID, LoaderID: frame.LoaderID},
		parentID:      parentID,
		origin:        origin,
		host:          host,
		isSessionRoot: parent == "",
	}
	if known := f.byID[frame.ID]; known != nil && known.isSessionRoot && !indexed.isSessionRoot {
		// The parent report can supply the edge but cannot replace the
		// document served by the iframe's own session.
		indexed = known
		indexed.parentID = parentID
	}
	f.byID[frame.ID] = indexed
	for _, child := range tree.ChildFrames {
		f.index(pageID, child, sessionID, frame.ID)
	}
}

// subtree lists a frame and every frame nested in it, parents before their
// children. A frame that the read did not find is listed alone.
func (f *pageFrames) subtree(id cdp.FrameID) []cdp.FrameID {
	childrenByParent := make(map[cdp.FrameID][]cdp.FrameID)
	for childID, frame := range f.byID {
		childrenByParent[frame.parentID] = append(childrenByParent[frame.parentID], childID)
	}
	out := []cdp.FrameID{id}
	seen := map[cdp.FrameID]bool{id: true}
	for i := 0; i < len(out); i++ {
		children := childrenByParent[out[i]]
		slices.Sort(children)
		for _, childID := range children {
			if seen[childID] {
				continue
			}
			seen[childID] = true
			out = append(out, childID)
		}
	}
	return out
}

// frameOrigin returns a frame document's origin and host:
//   - the origin of the frame's URL, when the URL has a host;
//   - else the security origin that the document took from the document that
//     made it, as about:blank, about:srcdoc, and blob: documents do;
//   - else about:blank or another about: URL itself;
//   - else no origin when neither field identifies a site.
func frameOrigin(frame *cdp.Frame) (origin, host string) {
	origin, host = originOf(frame.URL)
	if host != "" {
		return origin, host
	}
	if inherited, inheritedHost := originOf(frame.SecurityOrigin); inheritedHost != "" {
		return inherited, inheritedHost
	}
	if u, err := url.Parse(frame.URL); err == nil && strings.EqualFold(u.Scheme, "about") {
		return frame.URL, ""
	}
	return "", ""
}

// readEffectiveFrameOrigin reads the document's effective origin in LeapMux's world.
// Chromium can report "://" in the frame tree for both inherited and
// sandboxed srcdoc documents. An opaque document has no host.
func (p *Page) readEffectiveFrameOrigin(ctx context.Context, ref NodeRef) (origin, host string) {
	for attempt := 0; ; attempt++ {
		contextID, err := p.worldContext(ctx, ref.SessionID, ref.FrameID)
		if err != nil {
			return "", ""
		}
		key := worldKey{ref.SessionID, contextID}
		p.s.mu.Lock()
		cached := p.worlds[key]
		p.s.mu.Unlock()
		var result runtime.EvaluateResult
		err = p.callOn(ctx, ref.SessionID, runtime.CommandEvaluate,
			&runtime.EvaluateParams{Expression: "globalThis.origin", ContextID: contextID, ReturnByValue: ptrconv.Ptr(true)}, &result)
		var browserErr *cdpconn.Error
		if errors.As(err, &browserErr) && strings.Contains(browserErr.Message, "context") && attempt == 0 {
			if cached != nil {
				p.forgetWorld(cached)
			}
			continue
		}
		if err != nil || result.ExceptionDetails != nil || result.Result == nil {
			return "", ""
		}
		var effective string
		if json.Unmarshal(result.Result.Value, &effective) != nil {
			return "", ""
		}
		origin, host = originOf(effective)
		if host == "" {
			return "", ""
		}
		return origin, host
	}
}

type iframePlacement struct {
	parentSession string
	owner         cdp.BackendNodeID
	origin        point
	// Basis vectors mapping 1 child CSS px along X and Y into parent
	// coordinates: parent = origin + local.x*(ux, uy) + local.y*(vx, vy).
	ux, uy float64
	vx, vy float64
}

func (p iframePlacement) toParent(local point) point {
	return point{
		x: p.origin.x + local.x*p.ux + local.y*p.vx,
		y: p.origin.y + local.x*p.uy + local.y*p.vy,
	}
}

func (p iframePlacement) fromParent(parent point) point {
	dx := parent.x - p.origin.x
	dy := parent.y - p.origin.y
	det := p.ux*p.vy - p.uy*p.vx
	return point{
		x: (dx*p.vy - dy*p.vx) / det,
		y: (p.ux*dy - p.uy*dx) / det,
	}
}

func placeInPage(local point, placements []iframePlacement) point {
	for _, placement := range placements {
		local = placement.toParent(local)
	}
	return local
}

// quadsRect returns the axis-aligned enclosing rectangle of quads, or nil when
// quads contains no vertex pairs.
func quadsRect(quads []cdpdom.Quad) *leapmuxv1.BrowserRect {
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	hasPoint := false
	for _, quad := range quads {
		for i := 0; i+1 < len(quad); i += 2 {
			minX, maxX = math.Min(minX, quad[i]), math.Max(maxX, quad[i])
			minY, maxY = math.Min(minY, quad[i+1]), math.Max(maxY, quad[i+1])
			hasPoint = true
		}
	}
	if !hasPoint {
		return nil
	}
	return &leapmuxv1.BrowserRect{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

// placeRect maps a rectangle from frame coordinates into an axis-aligned
// bounding box in the page viewport by projecting all four corners.
func placeRect(rect *leapmuxv1.BrowserRect, placements []iframePlacement) *leapmuxv1.BrowserRect {
	x0, y0 := rect.GetX(), rect.GetY()
	x1, y1 := x0+rect.GetWidth(), y0+rect.GetHeight()
	corners := [4]point{
		placeInPage(point{x0, y0}, placements),
		placeInPage(point{x1, y0}, placements),
		placeInPage(point{x1, y1}, placements),
		placeInPage(point{x0, y1}, placements),
	}
	minX, maxX := corners[0].x, corners[0].x
	minY, maxY := corners[0].y, corners[0].y
	for _, c := range corners[1:] {
		minX, maxX = math.Min(minX, c.x), math.Max(maxX, c.x)
		minY, maxY = math.Min(minY, c.y), math.Max(maxY, c.y)
	}
	return &leapmuxv1.BrowserRect{
		X:      minX,
		Y:      minY,
		Width:  maxX - minX,
		Height: maxY - minY,
	}
}

// iframePlacements returns the steps from a frame to the page viewport.
// CDP element geometry is already relative to its renderer's viewport.
// DOM rectangles from JavaScript also need their own frame's placement.
func (p *Page) iframePlacements(ctx context.Context, sessionID string, frameID cdp.FrameID, documentLocal bool) ([]iframePlacement, error) {
	if sessionID == p.sessionID && (!documentLocal || frameID == p.mainFrame()) {
		return nil, nil
	}
	frames, err := p.readFrames(ctx)
	if err != nil {
		return nil, err
	}
	return p.iframePlacementsFromFrames(ctx, frames, sessionID, frameID, documentLocal)
}

// iframePlacementsFromFrames computes iframe placements using a previously
// read frame tree, avoiding a second readFrames RPC pass.
func (p *Page) iframePlacementsFromFrames(ctx context.Context, frames *pageFrames, sessionID string, frameID cdp.FrameID, documentLocal bool) ([]iframePlacement, error) {
	if sessionID == p.sessionID && (!documentLocal || frameID == p.mainFrame()) {
		return nil, nil
	}
	var placements []iframePlacement
	visited := make(map[cdp.FrameID]bool)
	for frameID != frames.main {
		if visited[frameID] {
			return nil, &ActionError{Message: "the iframe's layout could not be verified"}
		}
		visited[frameID] = true
		frame := frames.byID[frameID]
		parentSession := p.sessionID
		parentID := frames.main
		if frame != nil && frame.parentID != "" {
			parent := frames.byID[frame.parentID]
			if parent == nil {
				return nil, &ActionError{Message: "the iframe's parent document could not be verified"}
			}
			parentSession = parent.ref.SessionID
			parentID = frame.parentID
		}
		if sessionID != parentSession || documentLocal {
			placement, err := p.readIframePlacement(ctx, parentSession, frameID)
			if err != nil {
				return nil, err
			}
			placements = append(placements, placement)
		}
		frameID, sessionID = parentID, parentSession
		documentLocal = false
	}
	return placements, nil
}

// isAffineQuad reports whether q is a non-degenerate parallelogram within
// floating-point tolerance (accepting sub-ULP drift and CSS 2D affine
// transforms while rejecting 3D perspective trapezoids and collapsed quads).
func isAffineQuad(q cdpdom.Quad) bool {
	if len(q) != 8 {
		return false
	}
	for _, v := range q {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	e01 := math.Hypot(q[2]-q[0], q[3]-q[1])
	e12 := math.Hypot(q[4]-q[2], q[5]-q[3])
	e23 := math.Hypot(q[6]-q[4], q[7]-q[5])
	e30 := math.Hypot(q[0]-q[6], q[1]-q[7])
	maxEdge := max(e01, e12, e23, e30)
	if maxEdge == 0 {
		return false
	}
	// In any parallelogram, opposite vertices satisfy p0 + p2 == p1 + p3.
	errX := (q[0] + q[4]) - (q[2] + q[6])
	errY := (q[1] + q[5]) - (q[3] + q[7])
	tol := math.Max(1e-2, 1e-3*maxEdge)
	if math.Hypot(errX, errY) > tol {
		return false
	}
	cross := (q[2]-q[0])*(q[7]-q[1]) - (q[3]-q[1])*(q[6]-q[0])
	return math.Abs(cross) > 1e-6
}

func (p *Page) readIframePlacement(ctx context.Context, parentSession string, frameID cdp.FrameID) (iframePlacement, error) {
	var owner cdpdom.GetFrameOwnerResult
	if err := p.callOn(ctx, parentSession, cdpdom.CommandGetFrameOwner, &cdpdom.GetFrameOwnerParams{FrameID: frameID}, &owner); err != nil {
		return iframePlacement{}, fmt.Errorf("locate the iframe in its parent: %w", err)
	}
	var box cdpdom.GetBoxModelResult
	if err := p.callOn(ctx, parentSession, cdpdom.CommandGetBoxModel, &cdpdom.GetBoxModelParams{BackendNodeID: owner.BackendNodeID}, &box); err != nil {
		return iframePlacement{}, fmt.Errorf("read the iframe's content box: %w", err)
	}
	if owner.BackendNodeID == 0 || box.Model == nil || len(box.Model.Content) != 8 || len(box.Model.Border) != 8 ||
		box.Model.Width <= 0 || box.Model.Height <= 0 {
		return iframePlacement{}, &ActionError{Message: "the iframe has no usable content box"}
	}
	quad := box.Model.Content
	border := box.Model.Border
	if !isAffineQuad(quad) || !isAffineQuad(border) {
		return iframePlacement{}, &ActionError{Message: "the iframe has a perspective or degenerate content box"}
	}
	// Chromium gives the transformed border quad and the original CSS
	// dimensions. Dividing the transformed basis edges by the CSS dimensions
	// recovers the 2D affine mapping from the child viewport into the parent.
	w, h := float64(box.Model.Width), float64(box.Model.Height)
	ux, uy := (border[2]-border[0])/w, (border[3]-border[1])/w
	vx, vy := (border[6]-border[0])/h, (border[7]-border[1])/h
	det := ux*vy - uy*vx
	if math.IsNaN(det) || math.IsInf(det, 0) || math.Abs(det) <= 1e-9 {
		return iframePlacement{}, &ActionError{Message: "the iframe has no usable transform"}
	}
	return iframePlacement{
		parentSession: parentSession,
		owner:         owner.BackendNodeID,
		origin:        point{quad[0], quad[1]},
		ux:            ux,
		uy:            uy,
		vx:            vx,
		vy:            vy,
	}, nil
}

// originOf returns the origin of a page URL, such as "https://github.com",
// and its host; a URL with no host, such as about:blank, is its own origin
// and has no host.
func originOf(rawURL string) (origin, host string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL, ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), u.Hostname()
}

// isAppHost reports whether a host serves an app origin.
func (s *Session) isAppHost(host string) bool {
	if host == "" {
		return false
	}
	if isLocalhostName(host) {
		return true
	}
	proxy := s.Proxy()
	if proxy == nil {
		return false
	}
	class, ok := proxy.HostClass(host)
	return ok && class == ClassLocal
}
