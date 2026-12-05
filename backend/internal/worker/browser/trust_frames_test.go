package browser

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The frames of the app page that frameTrustFixture builds: the main frame
// on an app origin, a frame of a payment site, and a frame of an ad site.
const (
	appFrame = "frame-1"
	payFrame = "frame-pay"
	adFrame  = "frame-ads"
)

// The backend nodes and the objects of the fixture's elements, and the
// execution contexts of LeapMux's world in the main frame and in the payment
// frame.
const (
	appButtonNode = 10
	payButtonNode = 20
	adButtonNode  = 30
	iframeObject  = "obj-iframe"
	focusOwner    = "obj-focus-owner"
	focusInput    = "obj-focus-input"
	appWorld      = 500
	payWorld      = 600
)

// frameTrustFixture is an agent's session on an app page that embeds two
// frames of other sites. The fake browser answers for the elements that the
// tests target:
//   - the backend node of each frame's button, and the element at a point,
//     whose frame the hit test reports by the point's x;
//   - an <iframe> element that the selector "iframe" finds in the main frame;
//   - the focus, which a test can move into the payment frame.
//
// It records the functions that run on an element, so a test sees whether an
// eval on an element ran.
type frameTrustFixture struct {
	*trustFixture
	p *Page

	mu         sync.Mutex
	focusInPay bool
	functions  []string
}

func newFrameTrustFixture(t *testing.T) *frameTrustFixture {
	t.Helper()
	f := &frameTrustFixture{trustFixture: newTrustFixture(t, nil)}
	f.goTo("http://localhost:3000/")
	f.p = pageOf(t, f.s, "")
	for _, frame := range []struct{ id, url, origin string }{
		{payFrame, "https://pay.test/widget", "https://pay.test"},
		{adFrame, "https://ads.test/banner", "https://ads.test"},
	} {
		f.server.emit(f.p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": frame.id, "parentId": appFrame, "loaderId": "loader-" + frame.id, "url": frame.url, "securityOrigin": frame.origin, "mimeType": "text/html",
		}})
	}
	eventually(t, "the page's frames", func() bool { return f.loaderOf(payFrame) != "" && f.loaderOf(adFrame) != "" })

	f.server.hook("DOM.resolveNode", func(params json.RawMessage) (any, error) {
		var p struct {
			BackendNodeID int `json:"backendNodeId"`
		}
		_ = json.Unmarshal(params, &p)
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-" + strconv.Itoa(p.BackendNodeID)}}, nil
	})
	// x < 100 is in the app's own document, 100 <= x < 200 in the payment
	// frame, and x >= 200 in the ad frame.
	f.server.hook("DOM.getNodeForLocation", func(params json.RawMessage) (any, error) {
		var p struct {
			X int `json:"x"`
		}
		_ = json.Unmarshal(params, &p)
		switch {
		case p.X < 100:
			return map[string]any{"backendNodeId": appButtonNode, "frameId": appFrame}, nil
		case p.X < 200:
			return map[string]any{"backendNodeId": payButtonNode, "frameId": payFrame}, nil
		default:
			return map[string]any{"backendNodeId": adButtonNode, "frameId": adFrame}, nil
		}
	})
	// The <iframe> element and the focused frame owner own the payment
	// frame; every other element owns no frame.
	f.server.hook("DOM.describeNode", func(params json.RawMessage) (any, error) {
		var p struct {
			ObjectID string `json:"objectId"`
		}
		_ = json.Unmarshal(params, &p)
		node := map[string]any{"nodeId": 0, "backendNodeId": 1, "nodeType": 1, "nodeName": "BUTTON", "localName": "button", "nodeValue": ""}
		if p.ObjectID == iframeObject || p.ObjectID == focusOwner {
			node = map[string]any{"nodeId": 0, "backendNodeId": 99, "nodeType": 1, "nodeName": "IFRAME", "localName": "iframe", "nodeValue": "", "frameId": payFrame}
		}
		return map[string]any{"node": node}, nil
	})
	f.server.hook("Page.createIsolatedWorld", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		if p.FrameID == payFrame {
			return map[string]any{"executionContextId": payWorld}, nil
		}
		return map[string]any{"executionContextId": appWorld}, nil
	})
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
			ContextID  int    `json:"contextId"`
		}
		_ = json.Unmarshal(params, &p)
		switch {
		case strings.HasPrefix(p.Expression, "document.querySelector("):
			return map[string]any{"result": map[string]any{"type": "object", "objectId": iframeObject}}, nil
		case p.Expression == focusedElementJS:
			f.mu.Lock()
			inPay := f.focusInPay
			f.mu.Unlock()
			switch {
			case !inPay:
				return map[string]any{"result": map[string]any{"type": "object", "subtype": "null", "value": nil}}, nil
			case p.ContextID == payWorld:
				// The payment frame's world sees its input.
				return map[string]any{"result": map[string]any{"type": "object", "objectId": focusInput}}, nil
			default:
				// The main frame's world sees the frame's owner.
				return map[string]any{"result": map[string]any{"type": "object", "objectId": focusOwner}}, nil
			}
		}
		f.evalMu.Lock()
		f.evaluated = append(f.evaluated, p.Expression)
		f.evalMu.Unlock()
		return map[string]any{"result": map[string]any{"type": "number", "value": 2, "description": "2"}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			ObjectID            string `json:"objectId"`
			FunctionDeclaration string `json:"functionDeclaration"`
		}
		_ = json.Unmarshal(params, &p)
		f.mu.Lock()
		f.functions = append(f.functions, p.FunctionDeclaration)
		f.mu.Unlock()
		switch p.ObjectID {
		case focusOwner:
			return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"password": false, "frame": true}}}, nil
		case focusInput:
			return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"password": false, "frame": false}}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
	})
	return f
}

// ranOnElement reports whether a function that holds text ran on an element,
// as an eval on an element does.
func (f *frameTrustFixture) ranOnElement(text string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.ContainsFunc(f.functions, func(fn string) bool { return strings.Contains(fn, text) })
}

// loaderOf is the document that the page recorded for a frame.
func (f *frameTrustFixture) loaderOf(frameID string) cdp.LoaderID {
	f.s.mu.Lock()
	defer f.s.mu.Unlock()
	return f.p.frames[cdp.FrameID(frameID)]
}

// refIn assigns a ref to a frame's button in the frame's current document,
// as a snapshot of the page does.
func (f *frameTrustFixture) refIn(frameID string, backend int) *leapmuxv1.BrowserLocator {
	ref := f.s.refs.Assign(NodeRef{PageID: f.p.id, SessionID: f.p.sessionID, FrameID: cdp.FrameID(frameID), LoaderID: f.loaderOf(frameID), BackendNodeID: cdp.BackendNodeID(backend), Role: "button", Name: "Go"})
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}}
}

func pointAt(x float64) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: x, Y: 20}}}
}

func evalOn(loc *leapmuxv1.BrowserLocator, expression string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: expression, Element: loc}}}
}

// approvalBeforeRun waits for the approval that the action asks for, and
// fails at once when the action ended without one.
func (f *frameTrustFixture) approvalBeforeRun(done <-chan error) *leapmuxv1.BrowserApproval {
	f.t.Helper()
	select {
	case approval := <-f.announced:
		return approval
	case err := <-done:
		f.t.Fatalf("the action ended without asking the user: %v", err)
		return nil
	case <-time.After(30 * time.Second):
		f.t.Fatal("no approval was announced")
		return nil
	}
}

// requireRunsAtOnce runs an action that needs no approval.
func (f *frameTrustFixture) requireRunsAtOnce(req *leapmuxv1.ActOnBrowserRequest, why string) {
	f.t.Helper()
	_, err := f.s.Act(f.t.Context(), f.agent, req, ActionOptions{})
	require.NoError(f.t, err, why)
	assert.Empty(f.t, f.announced, why)
}

// requireAsksFor runs an action that waits for one approval of origin, and
// denies it.
func (f *frameTrustFixture) requireAsksFor(req *leapmuxv1.ActOnBrowserRequest, origin, why string) {
	f.t.Helper()
	done := f.actAsync(f.t.Context(), f.agent, req)
	approval := f.approvalBeforeRun(done)
	assert.Equal(f.t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, approval.GetKind(), why)
	assert.Equal(f.t, origin, approval.GetOrigin(), why)
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY)
	requireActionRefused(f.t, f.result(done), msgApprovalDenied)
}

func TestTrustAFrameOfAnotherSiteInAnAppPageWaitsForTheUser(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)

	f.requireRunsAtOnce(evalOn(f.refIn(appFrame, appButtonNode), "'app ref'"), "a ref in the app's own document")
	f.requireRunsAtOnce(evalOn(pointAt(50), "'app point'"), "a point over the app's own document")
	f.requireRunsAtOnce(evalRequest("'page'", 0), "an eval with no element runs in the app's main frame")

	f.requireAsksFor(evalOn(f.refIn(payFrame, payButtonNode), "'pay ref'"), "https://pay.test", "a ref in the payment frame")
	f.requireAsksFor(evalOn(pointAt(150), "'pay point'"), "https://pay.test", "a point over the payment frame")
	f.requireAsksFor(evalOn(&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: "iframe"}}, "'owner'"), "https://pay.test", "the <iframe> element that holds the payment frame")
	assert.False(t, f.ranOnElement("'pay ref'") || f.ranOnElement("'pay point'") || f.ranOnElement("'owner'"), "no denied action ran")

	// Allow once runs the action; the frame's site is not allowed for later.
	done := f.actAsync(t.Context(), f.agent, evalOn(f.refIn(payFrame, payButtonNode), "'pay once'"))
	approval := f.approvalBeforeRun(done)
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))
	assert.True(t, f.ranOnElement("'pay once'"))
	f.requireAsksFor(evalOn(pointAt(150), "'pay again'"), "https://pay.test", "Allow once allows nothing more")
}

func TestTrustKeysIntoAFocusedFrameWaitForTheUser(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	press := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Keys: "Enter"}}}
	f.requireRunsAtOnce(press, "keys into the app's own document")

	f.mu.Lock()
	f.focusInPay = true
	f.mu.Unlock()
	f.requireAsksFor(press, "https://pay.test", "keys follow the focus into the payment frame")
	typing := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "4242"}}}
	f.requireAsksFor(typing, "https://pay.test", "typed text follows the focus too")

	before := f.server.called("Input.dispatchKeyEvent")
	done := f.actAsync(t.Context(), f.agent, press)
	approval := f.approvalBeforeRun(done)
	assert.Equal(t, "https://pay.test", approval.GetOrigin())
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))
	assert.Greater(t, f.server.called("Input.dispatchKeyEvent"), before)
}

func TestTrustChecksTheFrameThatReceivesKeysAfterFocus(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	f.server.hook("DOM.focus", func(json.RawMessage) (any, error) {
		f.mu.Lock()
		f.focusInPay = true
		f.mu.Unlock()
		return nil, nil
	})
	req := &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{
			Keys:    "Enter",
			Locator: f.refIn(appFrame, appButtonNode),
		}},
	}
	_, err := f.s.Act(t.Context(), f.agent, req, ActionOptions{})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, "https://pay.test")
	assert.Zero(t, f.server.called("Input.dispatchKeyEvent"))
}

func TestTrustADragAcrossTwoSitesAsksForEach(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	drag := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: pointAt(150), To: pointAt(250)}}}
	done := f.actAsync(t.Context(), f.agent, drag)
	first := f.approvalBeforeRun(done)
	assert.Equal(t, "https://pay.test", first.GetOrigin())
	f.answer(first.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	second := f.approvalBeforeRun(done)
	assert.Equal(t, "https://ads.test", second.GetOrigin(), "the drop's frame asks for its own site")
	assert.Equal(t, first.GetSummary(), second.GetSummary())
	f.answer(second.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))

	// The payment site is allowed for the tab now, and the ad site is not.
	f.requireRunsAtOnce(evalOn(pointAt(150), "'allowed'"), "an allowed frame's site")
	f.requireAsksFor(evalOn(pointAt(250), "'ads'"), "https://ads.test", "Allow once allowed nothing more")
}

// A frame whose document has no site, such as a data: frame, asks with no
// origin: there is no site to allow, so only Allow once and Deny answer it.
func TestTrustAFrameWithNoSiteAsksWithNoOrigin(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	f.server.emit(f.p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": adFrame, "parentId": appFrame, "loaderId": "loader-data", "url": "data:text/html,<button>Go</button>", "securityOrigin": "null", "mimeType": "text/html",
	}})
	eventually(t, "the data: frame", func() bool { return f.loaderOf(adFrame) == "loader-data" })

	done := f.actAsync(t.Context(), f.agent, evalOn(pointAt(250), "'opaque'"))
	approval := f.approvalBeforeRun(done)
	assert.Empty(t, approval.GetOrigin())
	var argErr *ArgumentError
	require.ErrorAs(t, f.s.AnswerApproval(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN), &argErr, "no site to allow")
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(done))
	assert.True(t, f.ranOnElement("'opaque'"))
	f.requireAsksFor(evalOn(pointAt(250), "'opaque again'"), "", "Allow once allowed nothing more")
}

func TestTrustAFrameThatMovesBeforeTheActionRunsNothing(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	done := f.actAsync(t.Context(), f.agent, evalOn(pointAt(150), "'moved'"))
	approval := f.approvalBeforeRun(done)
	// While the approval waits, the payment frame navigates to another site.
	f.server.emit(f.p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": payFrame, "parentId": appFrame, "loaderId": "loader-pay-2", "url": "https://elsewhere.test/", "securityOrigin": "https://elsewhere.test", "mimeType": "text/html",
	}})
	eventually(t, "the frame's navigation", func() bool { return f.loaderOf(payFrame) == "loader-pay-2" })
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	requireActionRefused(t, f.result(done), "a frame of the page moved to https://elsewhere.test")
	assert.False(t, f.ranOnElement("'moved'"))
}

// An action that reaches two sites asks for each in turn; a site that another
// action's answer allowed meanwhile asks no more.
func TestTrustASiteAllowedMeanwhileAsksNoMore(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	drag := &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{From: pointAt(150), To: pointAt(250)}}}
	dragged := f.actAsync(t.Context(), f.agent, drag)
	payApproval := f.approvalBeforeRun(dragged)
	require.Equal(t, "https://pay.test", payApproval.GetOrigin())

	// While the drag waits for the payment site, another action asks for the
	// ad site, and the user allows that site for the tab.
	evaluated := f.actAsync(t.Context(), f.agent, evalOn(pointAt(250), "'ads meanwhile'"))
	adsApproval := f.approvalBeforeRun(evaluated)
	require.Equal(t, "https://ads.test", adsApproval.GetOrigin())
	f.answer(adsApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	require.NoError(t, f.result(evaluated))
	assert.True(t, f.ranOnElement("'ads meanwhile'"))

	f.answer(payApproval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE)
	require.NoError(t, f.result(dragged), "the drop's site needs no answer any more")
	assert.Empty(t, f.announced, "the drag asked about the ad site no more")
	assert.Empty(t, f.s.State().GetApprovals())

	f.requireRunsAtOnce(evalOn(pointAt(250), "'ads allowed'"), "the ad site is allowed for the tab")
	f.requireAsksFor(evalOn(pointAt(150), "'pay again'"), "https://pay.test", "Allow once allowed the payment site for one action")
}

func TestTrustGrantCommittedBeforeApprovalInsertion(t *testing.T) {
	t.Parallel()
	f := newFrameTrustFixture(t)
	const origin = "https://pay.test"
	const write = leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE
	first := f.actAsync(t.Context(), f.agent, evalOn(pointAt(150), "'allow site'"))
	approval := f.approvalBeforeRun(first)
	require.Equal(t, origin, approval.GetOrigin())
	require.True(t, f.s.needsApproval(origin, "pay.test"), "the second call saw no grant before insertion")
	f.answer(approval.GetApprovalId(), leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN)
	require.NoError(t, f.result(first))

	// The delayed caller reaches insertion after the other approval committed.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- f.s.awaitApproval(ctx, f.agent, write, origin, "second action", time.Minute, true) }()
	select {
	case err := <-result:
		require.NoError(t, err)
	case redundant := <-f.announced:
		t.Fatalf("an approval was announced after the user allowed %s", redundant.GetOrigin())
	}
}
