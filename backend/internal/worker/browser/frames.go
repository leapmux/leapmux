package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"golang.org/x/sync/errgroup"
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
	p.s.mu.Lock()
	var iframes []string
	for sessionID, child := range p.children {
		if child.kind == "iframe" {
			iframes = append(iframes, sessionID)
		}
	}
	p.s.mu.Unlock()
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
	var world cdppage.CreateIsolatedWorldResult
	if err := p.callOn(ctx, ref.SessionID, cdppage.CommandCreateIsolatedWorld,
		&cdppage.CreateIsolatedWorldParams{FrameID: ref.FrameID, WorldName: isolatedWorldName}, &world); err != nil || world.ExecutionContextID == 0 {
		return "", ""
	}
	var result runtime.EvaluateResult
	if err := p.callOn(ctx, ref.SessionID, runtime.CommandEvaluate,
		&runtime.EvaluateParams{Expression: "globalThis.origin", ContextID: world.ExecutionContextID, ReturnByValue: ptr(true)}, &result); err != nil ||
		result.ExceptionDetails != nil || result.Result == nil {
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

type iframePlacement struct {
	parentSession string
	owner         cdp.BackendNodeID
	origin        point
	scale         point
}

func (p iframePlacement) fromParent(parent point) point {
	return point{x: (parent.x - p.origin.x) / p.scale.x, y: (parent.y - p.origin.y) / p.scale.y}
}

func placeInPage(local point, placements []iframePlacement) point {
	for _, placement := range placements {
		local.x = placement.origin.x + local.x*placement.scale.x
		local.y = placement.origin.y + local.y*placement.scale.y
	}
	return local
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
	if quad[0] >= quad[2] || quad[1] >= quad[5] || quad[1] != quad[3] ||
		quad[2] != quad[4] || quad[5] != quad[7] || quad[0] != quad[6] {
		return iframePlacement{}, &ActionError{Message: "the iframe has a rotated or skewed content box"}
	}
	// Chromium gives the transformed border quad and the original CSS
	// dimensions. Their ratio maps the child viewport into the parent.
	scale := point{x: (border[2] - border[0]) / float64(box.Model.Width), y: (border[5] - border[1]) / float64(box.Model.Height)}
	if scale.x <= 0 || scale.y <= 0 {
		return iframePlacement{}, &ActionError{Message: "the iframe has no usable scale"}
	}
	return iframePlacement{parentSession: parentSession, owner: owner.BackendNodeID, origin: point{quad[0], quad[1]}, scale: scale}, nil
}

// frameOffset places a picked frame in the page viewport. It returns zero
// when its caller cannot get the parent geometry.
func (p *Page) frameOffset(ctx context.Context, frameID cdp.FrameID) (float64, float64) {
	placement, err := p.readIframePlacement(ctx, p.sessionID, frameID)
	if err != nil {
		return 0, 0
	}
	return placement.origin.x, placement.origin.y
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

// hostClass is the address class that the session recorded for host at its
// first dial; false when the session never dialed it.
func (s *Session) hostClass(host string) (AddressClass, bool) {
	proxy := s.Proxy()
	if proxy == nil {
		return ClassUnknown, false
	}
	return proxy.HostClass(host)
}

// isAppHost reports whether a host serves an app origin.
func (s *Session) isAppHost(host string) bool {
	if host == "" {
		return false
	}
	if isLocalhostName(host) {
		return true
	}
	class, ok := s.hostClass(host)
	return ok && class == ClassLocal
}
