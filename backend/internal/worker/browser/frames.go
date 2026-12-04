package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
)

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
	ref      NodeRef
	parentID cdp.FrameID
	origin   string
	host     string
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
	for _, sessionID := range iframes {
		var childTree cdppage.GetFrameTreeResult
		if err := p.callOn(ctx, sessionID, cdppage.CommandGetFrameTree, nil, &childTree); err != nil || childTree.FrameTree == nil {
			// A frame that detaches during the read is gone: what it held
			// cannot take an action either.
			continue
		}
		frames.index(p.id, childTree.FrameTree, sessionID, "")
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
	f.byID[frame.ID] = &pageFrame{
		ref:      NodeRef{PageID: pageID, SessionID: sessionID, FrameID: frame.ID, LoaderID: frame.LoaderID},
		parentID: parentID,
		origin:   origin,
		host:     host,
	}
	for _, child := range tree.ChildFrames {
		f.index(pageID, child, sessionID, frame.ID)
	}
}

// subtree lists a frame and every frame nested in it, parents before their
// children. A frame that the read did not find is listed alone.
func (f *pageFrames) subtree(id cdp.FrameID) []cdp.FrameID {
	out := []cdp.FrameID{id}
	seen := map[cdp.FrameID]bool{id: true}
	for i := 0; i < len(out); i++ {
		var children []cdp.FrameID
		for childID, frame := range f.byID {
			if frame.parentID == out[i] && !seen[childID] {
				children = append(children, childID)
			}
		}
		slices.Sort(children)
		for _, childID := range children {
			seen[childID] = true
			out = append(out, childID)
		}
	}
	return out
}

// frameOrigin is the origin of a frame's document, as the trust zones read
// it, and its host:
//   - the origin of the frame's URL, when the URL has a host;
//   - else the security origin that the document took from the document that
//     made it, as about:blank, about:srcdoc, and blob: documents do;
//   - else about:blank or another about: URL itself, which is how the trust
//     zones always named a fresh page;
//   - else no origin: an opaque document, such as a data: frame or a
//     sandboxed frame, has no site that the user could allow.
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
// sandboxed srcdoc documents. An opaque document has no site to allow.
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
