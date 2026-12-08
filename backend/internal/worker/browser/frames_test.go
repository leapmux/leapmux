package browser

import (
	"encoding/json"
	"errors"
	"math"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestFrameOriginReadsTheSiteOfTheFramesDocument(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, url, securityOrigin string
		origin, host              string
	}{
		{"a URL with a host", "https://pay.test:8443/widget?x=1#top", "https://pay.test:8443", "https://pay.test:8443", "pay.test"},
		{"a URL with a host, whatever the security origin says", "http://localhost:3000/", "https://elsewhere.test", "http://localhost:3000", "localhost"},
		{"about:blank takes its maker's origin", "about:blank", "https://pay.test", "https://pay.test", "pay.test"},
		{"about:srcdoc takes its maker's origin", "about:srcdoc", "http://localhost:5173", "http://localhost:5173", "localhost"},
		{"a blob: URL takes its origin", "blob:https://pay.test/7d4c", "https://pay.test", "https://pay.test", "pay.test"},
		{"a fresh about:blank is its own origin", "about:blank", "://", "about:blank", ""},
		{"an opaque data: frame has no site", "data:text/html,<p>hi</p>", "null", "", ""},
		{"a sandboxed frame of no URL host has no site", "javascript:void(0)", "", "", ""},
	} {
		origin, host := frameOrigin(&cdp.Frame{URL: tc.url, SecurityOrigin: tc.securityOrigin})
		assert.Equal(t, tc.origin, origin, tc.name)
		assert.Equal(t, tc.host, host, tc.name)
	}
}

func TestPageFramesNestEachFrameUnderItsParent(t *testing.T) {
	t.Parallel()
	frames := &pageFrames{main: "main", byID: map[cdp.FrameID]*pageFrame{}}
	frames.index("p1", &cdppage.FrameTree{
		Frame: &cdp.Frame{ID: "main", URL: "http://localhost:3000/"},
		ChildFrames: []*cdppage.FrameTree{
			{Frame: &cdp.Frame{ID: "same-process", ParentID: "main", URL: "http://localhost:3000/inner"}},
		},
	}, "page-session", "")
	// An out-of-process iframe's own session reports its root frame with the
	// parent that lives in the page's process, and a frame nested in it.
	frames.index("p1", &cdppage.FrameTree{
		Frame:       &cdp.Frame{ID: "oopif", ParentID: "same-process", URL: "https://pay.test/"},
		ChildFrames: []*cdppage.FrameTree{{Frame: &cdp.Frame{ID: "nested", URL: "https://ads.test/"}}},
	}, "child-session", "")

	assert.Equal(t, []cdp.FrameID{"same-process", "oopif", "nested"}, frames.subtree("same-process"))
	assert.Equal(t, []cdp.FrameID{"main", "same-process", "oopif", "nested"}, frames.subtree("main"))
	assert.Equal(t, []cdp.FrameID{"gone"}, frames.subtree("gone"), "a frame that the read missed stands alone")
	assert.Equal(t, "child-session", frames.byID["nested"].ref.SessionID, "a frame lives in the session that reported it")
	assert.Equal(t, cdp.FrameID("oopif"), frames.byID["nested"].parentID, "a child of a report nests under the report's frame")
	assert.Equal(t, "https://ads.test", frames.byID["nested"].origin)

	// A cycle in the reports ends the walk instead of looping.
	frames.byID["main"].parentID = "nested"
	assert.Len(t, frames.subtree("main"), 4)
}

// An out-of-process iframe's own session reports its frame as a root, with no
// parent: the frame keeps the parent that the page's session reported, and
// takes the document and the session of its own report.
func TestPageFramesKeepTheParentThatThePagesSessionReported(t *testing.T) {
	t.Parallel()
	frames := &pageFrames{main: "main", byID: map[cdp.FrameID]*pageFrame{}}
	frames.index("p1", &cdppage.FrameTree{
		Frame:       &cdp.Frame{ID: "main", LoaderID: "L-main", URL: "https://shop.test/"},
		ChildFrames: []*cdppage.FrameTree{{Frame: &cdp.Frame{ID: "pay", ParentID: "main", LoaderID: "L-placeholder", URL: "about:blank"}}, {}},
	}, "page-session", "")
	frames.index("p1", &cdppage.FrameTree{Frame: &cdp.Frame{ID: "pay", LoaderID: "L-pay", URL: "https://pay.test/widget"}}, "pay-session", "")

	pay := frames.byID["pay"]
	require.NotNil(t, pay)
	assert.Equal(t, cdp.FrameID("main"), pay.parentID)
	assert.Equal(t, NodeRef{PageID: "p1", SessionID: "pay-session", FrameID: "pay", LoaderID: "L-pay"}, pay.ref)
	assert.Equal(t, "https://pay.test", pay.origin)
	assert.Equal(t, "pay.test", pay.host)
	assert.Equal(t, []cdp.FrameID{"main", "pay"}, frames.subtree("main"))

	frames.index("p1", &cdppage.FrameTree{}, "empty-session", "")
	assert.Len(t, frames.byID, 2, "a report with no frame adds nothing, and a child with no frame is skipped")
}

// The page reads its own frame tree and the tree of each out-of-process
// iframe on the iframe's session; a worker holds no frame and is not asked.
func TestReadFramesReadsEachOutOfProcessIframeButNoWorker(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-frames", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	navigated := func(sessionID, id, parentID, loaderID, url string) {
		frame := map[string]any{"id": id, "loaderId": loaderID, "url": url, "securityOrigin": "", "mimeType": "text/html"}
		if parentID != "" {
			frame["parentId"] = parentID
		}
		f.server.emit(sessionID, "Page.frameNavigated", map[string]any{"frame": frame})
	}
	navigated(p1.sessionID, "frame-1", "", "L-shop", "https://shop.test/")
	navigated(p1.sessionID, "pay", "frame-1", "L-placeholder", "about:blank")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "pay-session", "iframe", false))
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "worker-session", "worker", false))
	eventually(t, "both children", func() bool { return len(ChildKindsForTest(s, "p1")) == 2 })
	navigated("pay-session", "pay", "", "L-pay", "https://pay.test/widget")
	navigated("pay-session", "ad", "pay", "L-ad", "https://ads.test/")

	frames, err := p1.readFrames(t.Context())
	require.NoError(t, err)
	assert.Equal(t, cdp.FrameID("frame-1"), frames.main)
	assert.Equal(t, []cdp.FrameID{"frame-1", "pay", "ad"}, frames.subtree("frame-1"))
	assert.Equal(t, NodeRef{PageID: "p1", SessionID: "pay-session", FrameID: "pay", LoaderID: "L-pay"}, frames.byID["pay"].ref, "the iframe's own session holds its document")
	assert.Equal(t, "pay-session", frames.byID["ad"].ref.SessionID)
	assert.Equal(t, "https://shop.test", frames.byID["frame-1"].origin)
	asked := map[string]int{}
	for _, c := range f.server.callLog("Page.getFrameTree") {
		asked[c.sessionID]++
	}
	assert.Equal(t, 1, asked["pay-session"], "the iframe's session is asked once")
	assert.Zero(t, asked["worker-session"], "a worker is never asked for frames")
}

func TestReadFramesFailsWithoutTheMainFrame(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-frames-fails", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	var mu sync.Mutex
	var tree any
	var treeErr error
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return tree, treeErr
	})
	set := func(a any, err error) {
		mu.Lock()
		tree, treeErr = a, err
		mu.Unlock()
	}

	set(map[string]any{"frameTree": map[string]any{}}, nil)
	_, err := p1.readFrames(t.Context())
	require.EqualError(t, err, "the page has no frame")
	set(nil, errors.New("Target closed"))
	_, err = p1.readFrames(t.Context())
	require.ErrorContains(t, err, "read the page's frames")
	require.ErrorContains(t, err, "Target closed")
}

func TestPageFramesKeepTheOwningSessionWhenTheParentReportArrivesLater(t *testing.T) {
	t.Parallel()
	frames := &pageFrames{main: "main", byID: map[cdp.FrameID]*pageFrame{}}
	frames.index("p1", &cdppage.FrameTree{Frame: &cdp.Frame{
		ID: "child", LoaderID: "child-loader", URL: "https://app.test/",
	}}, "child-session", "")
	frames.index("p1", &cdppage.FrameTree{
		Frame: &cdp.Frame{ID: "main", LoaderID: "main-loader", URL: "https://parent.test/"},
		ChildFrames: []*cdppage.FrameTree{{Frame: &cdp.Frame{
			ID: "child", ParentID: "main", LoaderID: "placeholder-loader", URL: "about:blank",
		}}},
	}, "main-session", "")
	child := frames.byID["child"]
	assert.Equal(t, "child-session", child.ref.SessionID)
	assert.Equal(t, cdp.LoaderID("child-loader"), child.ref.LoaderID)
	assert.Equal(t, cdp.FrameID("main"), child.parentID)
}

func TestReadIframePlacementAffineRotatedSkewedAndDrift(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-affine-iframe", "")
	f.open(s)
	p := pageOf(t, s, "p1")

	var mu sync.Mutex
	var currentModel map[string]any
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 77}, nil
	})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return map[string]any{"model": currentModel}, nil
	})
	setModel := func(m map[string]any) {
		mu.Lock()
		currentModel = m
		mu.Unlock()
	}

	// 1. 90-degree clockwise rotation around origin (100, 50), 2x scale:
	//    u = (0, 2), v = (-2, 0). For CSS 200x100 border box:
	//    b0=(100,50), b1=(100,450), b2=(-100,450), b3=(-100,50).
	setModel(map[string]any{
		"width":   200,
		"height":  100,
		"border":  []float64{100, 50, 100, 450, -100, 450, -100, 50},
		"content": []float64{100, 50, 100, 450, -100, 450, -100, 50},
	})
	rot, err := p.readIframePlacement(t.Context(), p.sessionID, "child-rot")
	require.NoError(t, err)
	mapped := placeInPage(point{10, 20}, []iframePlacement{rot})
	assert.InDelta(t, 60, mapped.x, 1e-6)
	assert.InDelta(t, 70, mapped.y, 1e-6)
	roundTrip := rot.fromParent(mapped)
	assert.InDelta(t, 10, roundTrip.x, 1e-6)
	assert.InDelta(t, 20, roundTrip.y, 1e-6)

	// placeRect projects all 4 corners to an AABB (positive width/height).
	aabb := placeRect(&leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 30, Height: 40}, []iframePlacement{rot})
	assert.InDelta(t, -20, aabb.GetX(), 1e-6)
	assert.InDelta(t, 70, aabb.GetY(), 1e-6)
	assert.InDelta(t, 80, aabb.GetWidth(), 1e-6)
	assert.InDelta(t, 60, aabb.GetHeight(), 1e-6)

	// 2. Skewed iframe: u = (1, 0), v = (0.5, 1), CSS 200x100 at origin (10, 20).
	setModel(map[string]any{
		"width":   200,
		"height":  100,
		"border":  []float64{10, 20, 210, 20, 260, 120, 60, 120},
		"content": []float64{10, 20, 210, 20, 260, 120, 60, 120},
	})
	skew, err := p.readIframePlacement(t.Context(), p.sessionID, "child-skew")
	require.NoError(t, err)
	skewedPt := placeInPage(point{20, 40}, []iframePlacement{skew})
	assert.InDelta(t, 50, skewedPt.x, 1e-6)
	assert.InDelta(t, 60, skewedPt.y, 1e-6)
	unskewed := skew.fromParent(skewedPt)
	assert.InDelta(t, 20, unskewed.x, 1e-6)
	assert.InDelta(t, 40, unskewed.y, 1e-6)

	// 3. Sub-ULP float32 drift on an axis-aligned iframe is accepted.
	drift := math.Nextafter(20.0, 21.0)
	setModel(map[string]any{
		"width":   200,
		"height":  100,
		"border":  []float64{10, 20, 210, drift, 210, 120, 10, 120},
		"content": []float64{10, 20, 210, drift, 210, 120, 10, 120},
	})
	_, err = p.readIframePlacement(t.Context(), p.sessionID, "child-drift")
	require.NoError(t, err)

	// 4. Perspective trapezoid (non-affine) is rejected.
	setModel(map[string]any{
		"width":   200,
		"height":  100,
		"border":  []float64{20, 20, 200, 20, 240, 120, 0, 120},
		"content": []float64{20, 20, 200, 20, 240, 120, 0, 120},
	})
	_, err = p.readIframePlacement(t.Context(), p.sessionID, "child-persp")
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)

	// 5. Singular / collapsed quad is rejected.
	setModel(map[string]any{
		"width":   200,
		"height":  100,
		"border":  []float64{10, 20, 210, 20, 210, 20, 10, 20},
		"content": []float64{10, 20, 210, 20, 210, 20, 10, 20},
	})
	_, err = p.readIframePlacement(t.Context(), p.sessionID, "child-singular")
	require.ErrorAs(t, err, &actionErr)
}
