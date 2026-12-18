package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

func navigate(url string) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: url}}
}

func requireActionRefused(t *testing.T, err error, message string) {
	t.Helper()
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, message)
}

func TestActChecksTheController(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-act", "agent-tab")
	owner := Actor{AgentTabID: "agent-tab"}
	user := Actor{User: true}

	_, err := s.Act(t.Context(), user, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgTakeControl)

	_, err = s.Act(t.Context(), owner, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "the owner acts while the agents control")

	_, err = s.Act(t.Context(), Actor{AgentTabID: "other-agent"}, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "an explicitly targeted tab accepts another agent while agents control")

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = s.Act(t.Context(), owner, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)
	_, err = s.Act(t.Context(), user, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "the user acts while the user controls")
}

func TestActTakingControlEndsTheAgentsActionInFlight(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-takeover", "agent-tab")
	f.open(s)
	started := make(chan struct{})
	gate := make(chan struct{})
	t.Cleanup(func() { close(gate) })
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		close(started)
		<-gate
		return map[string]any{"frameId": "frame-1"}, nil
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.Act(t.Context(), Actor{AgentTabID: "agent-tab"}, navigate("https://example.com/"), ActionOptions{})
		done <- err
	}()
	<-started
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	requireActionRefused(t, testutil.Receive(t, done, "the agent's action to end"), msgUserTookControl)
}

func TestActTakingControlDuringEffectsPreservesCompletedAction(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-effect-takeover", "agent-tab")
	f.open(s)
	effects := clock.Trap().NewTimer("browser", "effects")
	defer effects.Close()
	done, outcome := actInBackground(ctx, s, Actor{AgentTabID: "agent-tab"}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 900, Height: 600}},
	})
	wait := effects.MustWait(ctx)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	wait.MustRelease(ctx)
	select {
	case <-done:
		got := outcome()
		require.NoError(t, got.err, "taking control during settleEffects after runAction succeeded must not overwrite nil with RefusedError")
		require.NotNil(t, got.resp)
		assert.Equal(t, int32(900), s.State().GetViewport().GetWidth())
	case <-ctx.Done():
		t.Fatal("the agent's action did not end")
	}
}

func TestActRefusesBadArgumentsBeforeAnythingMoves(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-args", "")
	f.open(s)
	user := Actor{User: true}
	for _, req := range []*leapmuxv1.ActOnBrowserRequest{
		navigate("javascript:alert(1)"),
		navigate("file:///etc/passwd"),
		navigate("data:text/html,hi"),
		navigate("chrome://settings"),
		{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, Url: "file:///etc/passwd"}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "x", DelayMs: maxTypeDelay + 1}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "x", DelayMs: -1}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Window{Window: &leapmuxv1.BrowserWindowAction{}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 100, Height: 800}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 800, Height: 800, DeviceScaleFactor: 5}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_History{}},
		{Action: &leapmuxv1.ActOnBrowserRequest_History{History: 100}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: "  "}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{}}},
		{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{}}},
		{},
	} {
		_, err := s.Act(t.Context(), user, req, ActionOptions{})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "request %v", req)
	}
	assert.Zero(t, f.server.called("Page.navigate"), "no refused URL reached the page")
	assert.Len(t, s.Pages(), 1, "no page opened")
}

func TestActRefusesAnUnexpectedURLAndAnOpenDialog(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-guards", "")
	f.open(s)
	user := Actor{User: true}
	req := navigate("https://example.com/")
	req.ExpectUrlPrefix = "https://example.com/"
	_, err := s.Act(t.Context(), user, req, ActionOptions{})
	requireActionRefused(t, err, "does not start with https://example.com/")
	assert.Zero(t, f.server.called("Page.navigate"))

	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "about:blank", "message": "Leave?", "type": "confirm", "hasBrowserHandler": false, "defaultPrompt": ""})
	eventually(t, "the dialog", func() bool { return p1.Dialog() != nil })
	_, err = s.Act(t.Context(), user, navigate("https://example.com/"), ActionOptions{})
	requireActionRefused(t, err, `"Leave?"`)
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}}}, ActionOptions{})
	require.NoError(t, err, "the dialog answer runs while a dialog is open")
	assert.Equal(t, 1, f.server.called("Page.handleJavaScriptDialog"))
}

func TestActReportsTheNavigationAndTheErrorsItCaused(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-effects", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		go func() {
			f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r-doc", "https://example.com/", map[string]any{}))
			f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
				"id": "frame-1", "loaderId": "loader-2", "url": "https://example.com/", "securityOrigin": "https://example.com", "mimeType": "text/html",
			}})
			f.server.emit(p1.sessionID, "Runtime.exceptionThrown", map[string]any{"timestamp": 1, "exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "description": "Error: boom"}}})
			f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("r-api", "https://example.com/api", map[string]any{}))
			f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": "r-api", "timestamp": 11.0, "type": "Fetch", "errorText": "net::ERR_FAILED", "canceled": false})
			f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "loaderId": "loader-2", "name": "DOMContentLoaded", "timestamp": 2})
		}()
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-2"}, nil
	})
	resp, err := s.Act(t.Context(), Actor{User: true}, navigate("https://example.com/"), ActionOptions{})
	require.NoError(t, err)
	effects := resp.GetEffects()
	assert.True(t, effects.GetNavigated())
	require.Len(t, effects.GetErrors(), 1)
	assert.Equal(t, "Error: boom", effects.GetErrors()[0].GetText())
	require.Len(t, effects.GetFailedRequests(), 1)
	assert.Equal(t, "net::ERR_FAILED", effects.GetFailedRequests()[0].GetFailure())
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())
	assert.Equal(t, "https://example.com/", resp.GetTarget().GetUrl())
}

func TestActPageOperations(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pages", "")
	f.open(s)
	user := Actor{User: true}
	op := func(kind leapmuxv1.BrowserPageOperation, pageID string) (*leapmuxv1.ActOnBrowserResponse, error) {
		return s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: kind, PageId: pageID}}}, ActionOptions{})
	}
	resp, err := op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, "")
	require.NoError(t, err)
	assert.Equal(t, []string{"p2"}, resp.GetEffects().GetOpenedPageIds())
	assert.Equal(t, "p2", s.ActivePageID(), "a new page becomes the active one")

	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, "p1")
	require.NoError(t, err)
	assert.Equal(t, "p1", s.ActivePageID())
	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, "p9")
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)

	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, "p9")
	require.ErrorAs(t, err, &notFound, "a page that the tab does not hold")
	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_UNSPECIFIED, "p1")
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.Equal(t, "the page operation is missing: new, select, or close", argErr.Message)
	assert.Len(t, s.Pages(), 2, "no refused operation closed a page")

	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, "p1")
	require.NoError(t, err)
	assert.Equal(t, "p2", s.ActivePageID(), "closing the active page selects another")
	_, err = op(leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, "p2")
	var limit *LimitError
	require.ErrorAs(t, err, &limit, "the last page stays")
}

func TestActSetsTheViewportOfEveryPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-viewport", "")
	f.open(s)
	before := f.server.called("Emulation.setDeviceMetricsOverride")
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, before+1, f.server.called("Emulation.setDeviceMetricsOverride"))
	wantViewport := &leapmuxv1.BrowserViewport{Width: 390, Height: 844, DeviceScaleFactor: 1}
	assert.True(t, proto.Equal(wantViewport, s.State().GetViewport()), "got %v, want %v", s.State().GetViewport(), wantViewport)
}

func TestEvalJSON(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "null", evalJSON(nil))
	assert.Equal(t, "null", evalJSON(&runtime.RemoteObject{Type: "undefined"}))
	assert.Equal(t, `{"a":1}`, evalJSON(&runtime.RemoteObject{Type: "object", Value: []byte(`{"a":1}`)}))
	assert.Equal(t, `"NaN"`, evalJSON(&runtime.RemoteObject{Type: "number", UnserializableValue: "NaN"}))
	for _, value := range []string{strings.Repeat("é", 60<<10), strings.Repeat("\"<&\n", 32<<10)} {
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		cut := evalJSON(&runtime.RemoteObject{Type: "string", Value: raw})
		assert.LessOrEqual(t, len(cut), maxEvalJSON)
		assert.Greater(t, len(cut), maxEvalJSON-8)
		var decoded string
		require.NoError(t, json.Unmarshal([]byte(cut), &decoded))
		assert.True(t, strings.HasPrefix(value, decoded))
	}
	raw := `{"items":["` + strings.Repeat("x", maxEvalJSON) + `"]}`
	cut := evalJSON(&runtime.RemoteObject{Type: "object", Value: []byte(raw)})
	assert.LessOrEqual(t, len(cut), maxEvalJSON)
	var summary struct {
		Truncated bool   `json:"truncated"`
		Preview   string `json:"preview"`
	}
	require.NoError(t, json.Unmarshal([]byte(cut), &summary))
	assert.True(t, summary.Truncated)
	assert.NotEmpty(t, summary.Preview)
	assert.True(t, strings.HasPrefix(raw, summary.Preview))
}

func TestActOnAClosedSessionFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-closed", "")
	f.m.CloseSession(s.key.UserID, "tab-closed")
	_, err := s.Act(context.Background(), Actor{User: true}, navigate(AboutBlank), ActionOptions{})
	require.ErrorIs(t, err, errSessionClosed)
}

// actionTarget scripts the one element that an action finds on the fake page
// through a selector: the answers of DOM.getContentQuads in turn, and of the
// functions that the action runs on it. The element contains the node of
// every hit test, unless functions answers containsFn otherwise.
type actionTarget struct {
	mu sync.Mutex
	// quads answers each DOM.getContentQuads in turn, and the last answer
	// repeats. An empty list of quads is an element with no size.
	quads [][][]float64
	reads int
	// functions answers Runtime.callFunctionOn by its function declaration,
	// in turn for each declaration; the last answer repeats. An error answers
	// with an exception.
	functions map[string][]any
	calls     map[string]int
	// evaluate answers Runtime.evaluate by its expression, beside the
	// selector's lookup.
	evaluate map[string]any
	// notRendered makes DOM.scrollIntoViewIfNeeded fail, as Chromium does for
	// an element with no layout box.
	notRendered bool
	// hitFails makes the hit test fail, as for a point outside the page.
	hitFails bool
}

// selectorLocator finds an element with a CSS selector.
func selectorLocator(selector string) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: selector}}
}

// pointLocator is a point of the page viewport.
func pointLocator(x, y float64) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: x, Y: y}}}
}

// scriptActionTarget installs the element on the fake. The selector finds the
// object "target-1"; DOM.resolveNode answers the object "node-<backend id>".
func scriptActionTarget(f *sessionFixture, target *actionTarget) *actionTarget {
	if target.functions == nil {
		target.functions = map[string][]any{}
	}
	target.calls = map[string]int{}
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &p)
		if strings.HasPrefix(p.Expression, "document.querySelector(") {
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "target-1"}}, nil
		}
		target.mu.Lock()
		answer, ok := target.evaluate[p.Expression]
		target.mu.Unlock()
		if ok {
			return answer, nil
		}
		return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
	})
	f.server.hook("DOM.scrollIntoViewIfNeeded", func(json.RawMessage) (any, error) {
		target.mu.Lock()
		defer target.mu.Unlock()
		if target.notRendered {
			return nil, errors.New("Node does not have a layout object")
		}
		return nil, nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		target.mu.Lock()
		defer target.mu.Unlock()
		quads := target.quads[min(target.reads, len(target.quads)-1)]
		target.reads++
		return map[string]any{"quads": quads}, nil
	})
	f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
		target.mu.Lock()
		defer target.mu.Unlock()
		if target.hitFails {
			return nil, errors.New("No node found at given location")
		}
		return map[string]any{"backendNodeId": 77, "frameId": "frame-1"}, nil
	})
	f.server.hook("DOM.resolveNode", func(params json.RawMessage) (any, error) {
		var p struct {
			BackendNodeID int `json:"backendNodeId"`
		}
		_ = json.Unmarshal(params, &p)
		return map[string]any{"object": map[string]any{"type": "object", "subtype": "node", "objectId": fmt.Sprintf("node-%d", p.BackendNodeID)}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			FunctionDeclaration string `json:"functionDeclaration"`
		}
		_ = json.Unmarshal(params, &p)
		target.mu.Lock()
		answers := target.functions[p.FunctionDeclaration]
		n := target.calls[p.FunctionDeclaration]
		target.calls[p.FunctionDeclaration]++
		target.mu.Unlock()
		var answer any
		switch {
		case len(answers) > 0:
			answer = answers[min(n, len(answers)-1)]
		case p.FunctionDeclaration == containsFn:
			answer = true
		case p.FunctionDeclaration == disabledFn:
			answer = false
		default:
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		}
		if err, ok := answer.(error); ok {
			return map[string]any{
				"result":           map[string]any{"type": "object", "subtype": "error"},
				"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "subtype": "error", "description": err.Error()}},
			}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": answer}}, nil
	})
	return target
}

// quadReads is the number of DOM.getContentQuads that the element answered.
func (a *actionTarget) quadReads() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reads
}

// boxQuad is the quad of a box, as DOM.getContentQuads gives it.
func boxQuad(x, y, width, height float64) []float64 {
	return []float64{x, y, x + width, y, x + width, y + height, x, y + height}
}

// actionMouseEvent is one Input.dispatchMouseEvent that the fake received.
type actionMouseEvent struct {
	Type       string   `json:"type"`
	X          float64  `json:"x"`
	Y          float64  `json:"y"`
	Button     string   `json:"button"`
	Buttons    int64    `json:"buttons"`
	ClickCount int64    `json:"clickCount"`
	Modifiers  int64    `json:"modifiers"`
	DeltaX     *float64 `json:"deltaX"`
	DeltaY     *float64 `json:"deltaY"`
}

// actionMouseEvents decodes the mouse events that the fake received, from the
// from-th one on.
func actionMouseEvents(t *testing.T, f *fakeCDPServer, from int) []actionMouseEvent {
	t.Helper()
	var out []actionMouseEvent
	for _, c := range f.callLog("Input.dispatchMouseEvent")[from:] {
		var e actionMouseEvent
		require.NoError(t, json.Unmarshal(c.params, &e))
		out = append(out, e)
	}
	return out
}

// actionTimer is one timer that the session armed on the mock clock.
type actionTimer struct {
	tag      string
	duration time.Duration
}

// actAndDriveTimers installs the timer trap BEFORE launching Act so the
// background goroutine cannot arm its first timer ahead of trap.Wait, then
// moves the mock clock to each timer until Act returns. The overall limit of
// an action's effects starts beside its quiet timer, which ends the wait first,
// so the clock never moves to the limit.
func actAndDriveTimers(t *testing.T, ctx context.Context, clock *quartz.Mock, s *Session, actor Actor, req *leapmuxv1.ActOnBrowserRequest) (actOutcome, []actionTimer) {
	t.Helper()
	trap := clock.Trap().NewTimer("browser")
	defer trap.Close()
	done, outcome := actInBackground(ctx, s, actor, req)
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-done:
		case <-waitCtx.Done():
		}
		cancel()
	}()
	var timers []actionTimer
	for {
		call, err := trap.Wait(waitCtx)
		if err != nil {
			return outcome(), timers
		}
		call.MustRelease(ctx)
		tag := call.Tags[len(call.Tags)-1]
		timers = append(timers, actionTimer{tag: tag, duration: call.Duration})
		if tag == "effects" {
			continue
		}
		clock.Advance(call.Duration).MustWait(ctx)
	}
}

// actOutcome is what Act returned.
type actOutcome struct {
	resp *leapmuxv1.ActOnBrowserResponse
	err  error
}

// actInBackground runs Act and closes done when it returns.
func actInBackground(ctx context.Context, s *Session, actor Actor, req *leapmuxv1.ActOnBrowserRequest) (done <-chan struct{}, outcome func() actOutcome) {
	finished := make(chan struct{})
	var got actOutcome
	go func() {
		defer close(finished)
		got.resp, got.err = s.Act(ctx, actor, req, ActionOptions{})
	}()
	return finished, func() actOutcome {
		<-finished
		return got
	}
}

func clickRequestAt(loc *leapmuxv1.BrowserLocator) *leapmuxv1.ActOnBrowserRequest {
	return &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: loc}}}
}

func requireActionErrorMessage(t *testing.T, err error, message string) {
	t.Helper()
	var action *ActionError
	require.ErrorAs(t, err, &action)
	assert.Equal(t, message, action.Message)
	assert.Equal(t, message, err.Error())
}

// A pointer action reads the element's box twice, 50 ms apart, and acts only
// when both reads agree: a box that moved between them waits 100 ms and
// checks again. The press lands at the center of the box that held still.
func TestActClickWaitsUntilTheElementHoldsStill(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-click-still", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{quads: [][][]float64{
		{boxQuad(10, 10, 40, 20)},
		{boxQuad(100, 200, 40, 20)},
	}})

	got, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, clickRequestAt(selectorLocator("#save")))
	require.NoError(t, got.err)
	assert.Equal(t, []actionTimer{
		{"stable-box", stableBoxDelay},
		{"actionability", actionabilityInterval},
		{"stable-box", stableBoxDelay},
		{"effects", effectsLimit},
		{"effects-quiet", effectsQuiet},
	}, timers, "one retry after the box moved, then the wait for the effects")
	assert.Equal(t, 4, target.quadReads(), "two reads in each round")
	assert.Equal(t, []actionMouseEvent{
		{Type: "mouseMoved", X: 120, Y: 210, Button: "none"},
		{Type: "mousePressed", X: 120, Y: 210, Button: "left", Buttons: 1, ClickCount: 1},
		{Type: "mouseReleased", X: 120, Y: 210, Button: "left", ClickCount: 1},
	}, actionMouseEvents(t, f.server, 0))
}

// Scrolling an out-of-process iframe commits a compositor frame before the
// caller reads a box or dispatches a pointer event. A frame of the main
// document does not: its hit testing and its layout are one renderer.
func TestScrollIntoViewOfAnOOPIFCommitsThePointerHitRegions(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-oopif-scroll", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	f.server.hook("Page.captureScreenshot", func(json.RawMessage) (any, error) {
		return map[string]any{"data": ""}, nil
	})

	require.NoError(t, (&element{p: p, sessionID: "frame-child", objectID: "btn"}).scrollIntoView(t.Context()))
	assert.Equal(t, 1, f.server.called("Page.captureScreenshot"), "the browser process must activate a frame before the pointer event")

	require.NoError(t, (&element{p: p, sessionID: p.sessionID, objectID: "btn"}).scrollIntoView(t.Context()))
	assert.Equal(t, 1, f.server.called("Page.captureScreenshot"), "the main frame's layout and hit testing are one renderer")
}

// A pointer action retries its checks every 100 ms for 5 s, then fails with
// the reason of the last check, and presses nothing.
func TestActClickGivesUpWhenTheElementStaysUnactionable(t *testing.T) {
	t.Parallel()
	still := [][][]float64{{boxQuad(100, 200, 40, 20)}}
	for _, tc := range []struct {
		name   string
		target *actionTarget
		reason string
	}{
		{"disabled", &actionTarget{quads: still, functions: map[string][]any{disabledFn: {true}}}, "it is disabled"},
		{"no size", &actionTarget{quads: [][][]float64{{}}}, "it has no size"},
		{"no area", &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 0.5, 20)}}}, "it has no size"},
		{"not rendered", &actionTarget{quads: still, notRendered: true}, "it is not rendered"},
		{"a hit test outside the page", &actionTarget{quads: still, hitFails: true}, "it is covered by something outside the page"},
		{"covered", &actionTarget{quads: still, functions: map[string][]any{containsFn: {false}, describeFn: {`<div id="veil">`}}}, `it is covered by <div id="veil">`},
		{"covered by a node that cannot be described", &actionTarget{quads: still, functions: map[string][]any{containsFn: {false}, describeFn: {errors.New("TypeError: detached")}}}, "it is covered by another element"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := testutil.NewQuartzMock(t)
			ctx := testutil.DeadlineContext(t)
			f := newSessionFixture(t, clock)
			s := f.session("tab-unactionable", "")
			f.open(s)
			scriptActionTarget(f, tc.target)
			start := clock.Now()

			got, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, clickRequestAt(selectorLocator("#save")))
			requireActionErrorMessage(t, got.err, "the element is not actionable: "+tc.reason)
			elapsed := clock.Since(start)
			assert.GreaterOrEqual(t, elapsed, actionabilityTimeout, "the action retries for the whole 5 s")
			assert.Less(t, elapsed, actionabilityTimeout+actionabilityInterval+stableBoxDelay, "the action gives up at its deadline, not a round later")
			for _, timer := range timers {
				assert.Contains(t, []string{"stable-box", "actionability"}, timer.tag, "a failed action waits for no effects")
			}
			assert.Empty(t, actionMouseEvents(t, f.server, 0), "nothing is pressed")
		})
	}
}

// A click at a point skips the element checks; each press of a multiple click
// carries its count, the button, and the modifiers. A count below one clicks
// once, and a hover only moves the mouse.
func TestActClickAtAPointSendsEachPressOfTheCount(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-click-point", "")
	f.open(s)
	user := Actor{User: true}

	_, err := s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: pointLocator(30, 40), Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT, ClickCount: 2, Modifiers: modifierShift,
	}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []actionMouseEvent{
		{Type: "mouseMoved", X: 30, Y: 40, Button: "none", Modifiers: modifierShift},
		{Type: "mousePressed", X: 30, Y: 40, Button: "right", Buttons: 2, ClickCount: 1, Modifiers: modifierShift},
		{Type: "mouseReleased", X: 30, Y: 40, Button: "right", ClickCount: 1, Modifiers: modifierShift},
		{Type: "mousePressed", X: 30, Y: 40, Button: "right", Buttons: 2, ClickCount: 2, Modifiers: modifierShift},
		{Type: "mouseReleased", X: 30, Y: 40, Button: "right", ClickCount: 2, Modifiers: modifierShift},
	}, actionMouseEvents(t, f.server, 0))
	assert.Zero(t, f.server.called("DOM.getNodeForLocation"), "a point needs no element")

	from := len(f.server.callLog("Input.dispatchMouseEvent"))
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
		Locator: pointLocator(5, 6), Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_MIDDLE, ClickCount: -3,
	}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []actionMouseEvent{
		{Type: "mouseMoved", X: 5, Y: 6, Button: "none"},
		{Type: "mousePressed", X: 5, Y: 6, Button: "middle", Buttons: 4, ClickCount: 1},
		{Type: "mouseReleased", X: 5, Y: 6, Button: "middle", ClickCount: 1},
	}, actionMouseEvents(t, f.server, from))

	from = len(f.server.callLog("Input.dispatchMouseEvent"))
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Hover{Hover: &leapmuxv1.BrowserPointerAction{Locator: pointLocator(7, 8)}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []actionMouseEvent{{Type: "mouseMoved", X: 7, Y: 8, Button: "none"}}, actionMouseEvents(t, f.server, from))

	_, err = s.Act(t.Context(), user, clickRequestAt(&leapmuxv1.BrowserLocator{}), ActionOptions{})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr, "a click needs a ref, a selector, or a point")
}

func TestMouseButton(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		in      leapmuxv1.BrowserMouseButton
		button  string
		buttons int64
	}{
		{leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_LEFT, "left", 1},
		{leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_UNSPECIFIED, "left", 1},
		{leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT, "right", 2},
		{leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_MIDDLE, "middle", 4},
		{leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_NONE, "none", 0},
	} {
		button, buttons := mouseButton(tc.in)
		assert.Equal(t, tc.button, string(button), "%v", tc.in)
		assert.Equal(t, tc.buttons, buttons, "%v", tc.in)
	}
}

// A scroll turns the wheel at the viewport's center, at a point, or at an
// element's center. Each wheel event states both deltas, zero included,
// because Chromium refuses a wheel event without them.
func TestActScrollTurnsTheWheelAtItsTarget(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-scroll", "")
	f.open(s)
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}})
	scroll := func(loc *leapmuxv1.BrowserLocator, dx, dy float64) (actionMouseEvent, error) {
		t.Helper()
		from := len(f.server.callLog("Input.dispatchMouseEvent"))
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{Locator: loc, DeltaX: dx, DeltaY: dy}}}, ActionOptions{})
		events := actionMouseEvents(t, f.server, from)
		if err != nil {
			assert.Empty(t, events, "a refused scroll turns no wheel")
			return actionMouseEvent{}, err
		}
		require.Len(t, events, 1)
		return events[0], nil
	}
	requireWheel := func(e actionMouseEvent, x, y, dx, dy float64) {
		t.Helper()
		assert.Equal(t, "mouseWheel", e.Type)
		assert.Equal(t, [2]float64{x, y}, [2]float64{e.X, e.Y})
		require.NotNil(t, e.DeltaX, "deltaX is sent when it is zero")
		require.NotNil(t, e.DeltaY, "deltaY is sent when it is zero")
		assert.Equal(t, [2]float64{dx, dy}, [2]float64{*e.DeltaX, *e.DeltaY})
	}

	e, err := scroll(nil, 0, 300)
	require.NoError(t, err)
	requireWheel(e, defaultViewportWidth/2, defaultViewportHeight/2, 0, 300)
	e, err = scroll(pointLocator(5, 6), -40, 0)
	require.NoError(t, err)
	requireWheel(e, 5, 6, -40, 0)
	e, err = scroll(selectorLocator("#list"), 0, -120)
	require.NoError(t, err)
	requireWheel(e, 120, 210, 0, -120)

	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{Viewport: &leapmuxv1.BrowserViewport{Width: 390, Height: 844}}}, ActionOptions{})
	require.NoError(t, err)
	e, err = scroll(nil, 0, 10)
	require.NoError(t, err)
	requireWheel(e, 195, 422, 0, 10)

	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{}}})
	_, err = scroll(selectorLocator("#hidden"), 0, 10)
	requireActionErrorMessage(t, err, "the element has no size")
}

// actionDragEvent is one Input.dispatchDragEvent that the fake received.
type actionDragEvent struct {
	Type string  `json:"type"`
	X    float64 `json:"x"`
	Y    float64 `json:"y"`
	Data struct {
		Items []struct {
			MimeType string `json:"mimeType"`
			Data     string `json:"data"`
		} `json:"items"`
	} `json:"data"`
}

// A drag presses at its source, moves in five steps, and releases at its
// target. When the first move starts an HTML drag, which Chromium
// intercepts, the drag events carry the page's drag data to the target.
func TestActDragMovesInStepsAndCarriesAnInterceptedDrag(t *testing.T) {
	t.Parallel()
	for _, intercepted := range []bool{false, true} {
		t.Run(fmt.Sprintf("intercepted=%t", intercepted), func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-drag", "")
			f.open(s)
			p1 := pageOf(t, s, "p1")
			var once sync.Once
			f.server.hook("Input.dispatchMouseEvent", func(params json.RawMessage) (any, error) {
				var e actionMouseEvent
				_ = json.Unmarshal(params, &e)
				if intercepted && e.Type == "mouseMoved" && e.Buttons == 1 {
					// Chromium reports the drag before it answers the move.
					once.Do(func() {
						f.server.emit(p1.sessionID, "Input.dragIntercepted", map[string]any{"data": map[string]any{
							"items": []any{map[string]any{"mimeType": "text/plain", "data": "item-a"}}, "dragOperationsMask": 1,
						}})
					})
				}
				return nil, nil
			})
			_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{
				From: pointLocator(10, 10), To: pointLocator(60, 110),
			}}}, ActionOptions{})
			require.NoError(t, err)

			var intercepts []bool
			for _, c := range f.server.callLog("Input.setInterceptDrags") {
				var p struct {
					Enabled bool `json:"enabled"`
				}
				require.NoError(t, json.Unmarshal(c.params, &p))
				intercepts = append(intercepts, p.Enabled)
			}
			assert.Equal(t, []bool{true, false}, intercepts, "the interception is on for the drag only")

			var drags []actionDragEvent
			for _, c := range f.server.callLog("Input.dispatchDragEvent") {
				var d actionDragEvent
				require.NoError(t, json.Unmarshal(c.params, &d))
				drags = append(drags, d)
			}
			mouse := actionMouseEvents(t, f.server, 0)
			if !intercepted {
				assert.Empty(t, drags)
				assert.Equal(t, []actionMouseEvent{
					{Type: "mouseMoved", X: 10, Y: 10, Button: "none"},
					{Type: "mousePressed", X: 10, Y: 10, Button: "left", Buttons: 1, ClickCount: 1},
					{Type: "mouseMoved", X: 20, Y: 30, Button: "left", Buttons: 1},
					{Type: "mouseMoved", X: 30, Y: 50, Button: "left", Buttons: 1},
					{Type: "mouseMoved", X: 40, Y: 70, Button: "left", Buttons: 1},
					{Type: "mouseMoved", X: 50, Y: 90, Button: "left", Buttons: 1},
					{Type: "mouseMoved", X: 60, Y: 110, Button: "left", Buttons: 1},
					{Type: "mouseReleased", X: 60, Y: 110, Button: "left", ClickCount: 1},
				}, mouse)
				return
			}
			assert.Equal(t, []actionMouseEvent{
				{Type: "mouseMoved", X: 10, Y: 10, Button: "none"},
				{Type: "mousePressed", X: 10, Y: 10, Button: "left", Buttons: 1, ClickCount: 1},
				{Type: "mouseMoved", X: 20, Y: 30, Button: "left", Buttons: 1},
				{Type: "mouseReleased", X: 60, Y: 110, Button: "left", ClickCount: 1},
			}, mouse, "the intercepted drag moves through drag events, not mouse moves")
			var kinds []string
			for _, d := range drags {
				kinds = append(kinds, fmt.Sprintf("%s %g,%g", d.Type, d.X, d.Y))
				require.Len(t, d.Data.Items, 1)
				assert.Equal(t, "item-a", d.Data.Items[0].Data, "each drag event carries the page's drag data")
			}
			assert.Equal(t, []string{"dragEnter 20,30", "dragOver 30,50", "dragOver 40,70", "dragOver 50,90", "dragOver 60,110", "drop 60,110"}, kinds)
		})
	}
}

func TestActDragRefusesADropTargetWithNoSize(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-drag-nowhere", "")
	f.open(s)
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{}}})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{
		From: pointLocator(10, 10), To: selectorLocator("#nowhere"),
	}}}, ActionOptions{})
	requireActionErrorMessage(t, err, "the drop target has no size")
	assert.Empty(t, actionMouseEvents(t, f.server, 0), "the drag does not start")
	assert.Zero(t, f.server.called("Input.setInterceptDrags"))
}

func TestActUploadChecksTheFileInput(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		kind  map[string]any
		paths []string
		err   string
	}{
		{"not a file input", map[string]any{"file": false}, []string{"/a.txt"}, "the element is not an <input type=file>"},
		{"a disabled input", map[string]any{"file": true, "disabled": true}, []string{"/a.txt"}, "the file input is disabled"},
		{"two files for a single input", map[string]any{"file": true}, []string{"/a.txt", "/b.txt"}, "the file input takes one file"},
		{"one file", map[string]any{"file": true}, []string{"/a.txt"}, ""},
		{"two files for a multiple input", map[string]any{"file": true, "multiple": true}, []string{"/a.txt", "/b.txt"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-upload", "")
			f.open(s)
			scriptActionTarget(f, &actionTarget{functions: map[string][]any{fileInputFn: {tc.kind}}})
			_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{
				Locator: selectorLocator("#file"), Paths: tc.paths,
			}}}, ActionOptions{})
			given := f.server.callLog("DOM.setFileInputFiles")
			if tc.err != "" {
				requireActionErrorMessage(t, err, tc.err)
				assert.Empty(t, given, "a refused upload gives no file")
				return
			}
			require.NoError(t, err)
			require.Len(t, given, 1)
			var p struct {
				Files    []string `json:"files"`
				ObjectID string   `json:"objectId"`
			}
			require.NoError(t, json.Unmarshal(given[0].params, &p))
			assert.Equal(t, tc.paths, p.Files)
			assert.Equal(t, "target-1", p.ObjectID, "the files go to the input that the locator found")
		})
	}
}

// The select action turns each refusal of the page's script into a message,
// and lists the options when a value matches none: the value alone when it
// is also the label.
func TestActSelectExplainsEachRefusal(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		outcome map[string]any
		err     string
	}{
		{"not a select", map[string]any{"error": "not-select"}, "the element is not a <select>; click it and pick an option instead"},
		{"a disabled select", map[string]any{"error": "disabled"}, "the <select> is disabled"},
		{"two values for a single select", map[string]any{"error": "single"}, "the <select> takes one option, and the values match more than one"},
		{"no match", map[string]any{"error": "no-match", "missing": []string{"Green", "Teal"}, "options": []any{
			map[string]any{"value": "r", "label": "r"}, map[string]any{"value": "b", "label": "Blue"},
		}}, `no option matches "Green", "Teal"; the options are "r", "Blue" (value "b")`},
		{"a match", map[string]any{"selected": []string{"b"}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-select", "")
			f.open(s)
			scriptActionTarget(f, &actionTarget{functions: map[string][]any{selectFn: {tc.outcome}}})
			_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{
				Locator: selectorLocator("#color"), Values: []string{"Green", "Teal"},
			}}}, ActionOptions{})
			if tc.err != "" {
				requireActionErrorMessage(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			var sent []json.RawMessage
			for _, c := range f.server.callLog("Runtime.callFunctionOn") {
				var p struct {
					FunctionDeclaration string `json:"functionDeclaration"`
					Arguments           []struct {
						Value json.RawMessage `json:"value"`
					} `json:"arguments"`
				}
				require.NoError(t, json.Unmarshal(c.params, &p))
				if p.FunctionDeclaration == selectFn {
					require.Len(t, p.Arguments, 2)
					sent = append(sent, p.Arguments[0].Value)
					assert.JSONEq(t, "false", string(p.Arguments[1].Value), "a direct selection accepts option labels")
				}
			}
			require.Len(t, sent, 1)
			assert.JSONEq(t, `["Green","Teal"]`, string(sent[0]), "the page's script receives the values")
		})
	}
}

// check clicks only when the state differs, refuses to uncheck a radio, and
// fails when its click left the state as it was.
func TestActCheckClicksOnlyToChangeTheState(t *testing.T) {
	t.Parallel()
	still := [][][]float64{{boxQuad(100, 200, 20, 20)}}
	unchecked := map[string]any{"checkable": true, "checked": false}
	checked := map[string]any{"checkable": true, "checked": true}
	for _, tc := range []struct {
		name    string
		states  []any
		want    bool
		err     string
		clicked bool
	}{
		{"not checkable", []any{map[string]any{"checkable": false}}, true, "the element is not a checkbox, a radio button, or a switch", false},
		{"already checked", []any{checked}, true, "", false},
		{"already unchecked", []any{unchecked}, false, "", false},
		{"a radio to uncheck", []any{map[string]any{"checkable": true, "checked": true, "radio": true}}, false, "a radio button cannot be unchecked; check another one of its group", false},
		{"a click that changes it", []any{unchecked, unchecked, checked}, true, "", true},
		{"a click that the page ignores", []any{unchecked, unchecked}, true, "the click did not change the state; the page may handle the click itself", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-check", "")
			f.open(s)
			scriptActionTarget(f, &actionTarget{quads: still, functions: map[string][]any{checkStateFn: tc.states}})
			_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Check{Check: &leapmuxv1.BrowserCheckAction{
				Locator: selectorLocator("#agree"), Checked: tc.want,
			}}}, ActionOptions{})
			if tc.err != "" {
				requireActionErrorMessage(t, err, tc.err)
			} else {
				require.NoError(t, err)
			}
			events := actionMouseEvents(t, f.server, 0)
			if !tc.clicked {
				assert.Empty(t, events)
				return
			}
			assert.Equal(t, []actionMouseEvent{
				{Type: "mouseMoved", X: 110, Y: 210, Button: "none"},
				{Type: "mousePressed", X: 110, Y: 210, Button: "left", Buttons: 1, ClickCount: 1},
				{Type: "mouseReleased", X: 110, Y: 210, Button: "left", ClickCount: 1},
			}, events)
		})
	}
}

func TestEditableRefusal(t *testing.T) {
	t.Parallel()
	assert.NoError(t, editableRefusal("ok"))
	for state, message := range map[string]string{
		"select":         "the element is a <select>; use `leapmux browser select`",
		"disabled":       "the element is disabled",
		"readonly":       "the element is read-only",
		"type:checkbox":  "the element is an <input type=checkbox>, which takes no text",
		"type:file":      "the element is an <input type=file>, which takes no text",
		"not-editable":   "the element takes no text: it is not an input, a textarea, or editable content",
		"not-element":    "the element takes no text: it is not an input, a textarea, or editable content",
		"":               "the element takes no text: it is not an input, a textarea, or editable content",
		"something else": "the element takes no text: it is not an input, a textarea, or editable content",
	} {
		requireActionErrorMessage(t, editableRefusal(state), message)
	}
}

// fill focuses the element, selects its content, and inserts the text in its
// place; an empty text deletes the content with the Delete key instead.
func TestActFillReplacesTheContentOfTheElement(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-fill", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{functions: map[string][]any{editableFn: {"ok"}}})
	fill := func(text string) error {
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: selectorLocator("#name"), Text: text}}}, ActionOptions{})
		return err
	}
	require.NoError(t, fill("Ada"))
	var order []string
	for _, c := range f.server.callLog("DOM.focus", "Runtime.callFunctionOn", "Input.insertText", "Input.dispatchKeyEvent") {
		switch c.method {
		case "Runtime.callFunctionOn":
			var p struct {
				FunctionDeclaration string `json:"functionDeclaration"`
			}
			require.NoError(t, json.Unmarshal(c.params, &p))
			if p.FunctionDeclaration == selectContentFn {
				order = append(order, "select the content")
			}
		case "Input.insertText":
			var p struct {
				Text string `json:"text"`
			}
			require.NoError(t, json.Unmarshal(c.params, &p))
			order = append(order, "insert "+p.Text)
		default:
			order = append(order, c.method)
		}
	}
	assert.Equal(t, []string{"DOM.focus", "select the content", "insert Ada"}, order)

	require.NoError(t, fill(""))
	var keys []string
	for _, c := range f.server.callLog("Input.dispatchKeyEvent") {
		var p struct {
			Type string `json:"type"`
			Key  string `json:"key"`
		}
		require.NoError(t, json.Unmarshal(c.params, &p))
		keys = append(keys, p.Type+" "+p.Key)
	}
	assert.Equal(t, []string{"rawKeyDown Delete", "keyUp Delete"}, keys, "an empty text deletes the selected content")
	assert.Equal(t, 1, f.server.called("Input.insertText"), "an empty text inserts nothing")

	f.server.hook("DOM.focus", func(json.RawMessage) (any, error) { return nil, errors.New("Element is not focusable") })
	requireActionErrorMessage(t, fill("Grace"), "the element cannot take the focus")
	assert.Equal(t, 1, f.server.called("Input.insertText"), "a field that refused the focus gets no text")

	target.mu.Lock()
	target.functions[editableFn] = []any{"readonly"}
	target.mu.Unlock()
	requireActionErrorMessage(t, fill("Grace"), "the element is read-only")
}

// actionKeyEvents summarizes the key events and the inserted text that the
// fake received, in their order: "type key modifiers text" for a key event,
// "insert text" for inserted text.
func actionKeyEvents(t *testing.T, f *fakeCDPServer) []string {
	t.Helper()
	var out []string
	for _, c := range f.callLog("Input.dispatchKeyEvent", "Input.insertText") {
		var p struct {
			Type      string `json:"type"`
			Key       string `json:"key"`
			Modifiers int64  `json:"modifiers"`
			Text      string `json:"text"`
		}
		require.NoError(t, json.Unmarshal(c.params, &p))
		if c.method == "Input.insertText" {
			out = append(out, "insert "+p.Text)
			continue
		}
		out = append(out, fmt.Sprintf("%s %s %d %s", p.Type, p.Key, p.Modifiers, p.Text))
	}
	return out
}

// type sends each character of the US layout as its keys, with Shift where
// the character needs it, and inserts any other character as text. A delay
// pauses between two characters, never before the first or after the last.
func TestActTypePausesBetweenCharacters(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-type", "")
	f.open(s)
	typeText := func(text string, delay int32) []actionTimer {
		t.Helper()
		got, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: text, DelayMs: delay}}})
		require.NoError(t, got.err)
		return timers
	}

	timers := typeText("a€B", 250)
	assert.Equal(t, []actionTimer{
		{"type", 250 * time.Millisecond},
		{"type", 250 * time.Millisecond},
		{"effects", effectsLimit},
		{"effects-quiet", effectsQuiet},
	}, timers, "two pauses between three characters")
	assert.Equal(t, []string{
		"keyDown a 0 a", "keyUp a 0 ",
		"insert €",
		"rawKeyDown Shift 8 ", "keyDown B 8 B", "keyUp B 8 ", "keyUp Shift 0 ",
	}, actionKeyEvents(t, f.server))

	timers = typeText("x\n", 0)
	assert.Equal(t, []actionTimer{{"effects", effectsLimit}, {"effects-quiet", effectsQuiet}}, timers, "no delay, no pause")
	assert.Equal(t, []string{"keyDown x 0 x", "keyUp x 0 ", "keyDown Enter 0 \r", "keyUp Enter 0 "}, actionKeyEvents(t, f.server)[7:])
}

// press reads its chord before it focuses anything, so a bad chord moves
// nothing; a good one focuses its element and sends the chord's keys.
func TestActPressFocusesTheElementThenSendsTheChord(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-press", "")
	f.open(s)
	scriptActionTarget(f, &actionTarget{})
	press := func(keys string) error {
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: selectorLocator("#name"), Keys: keys}}}, ActionOptions{})
		return err
	}
	var argErr *ArgumentError
	require.ErrorAs(t, press("Control+Nope"), &argErr)
	assert.Zero(t, f.server.called("DOM.focus"), "a bad chord focuses nothing")
	assert.Empty(t, actionKeyEvents(t, f.server))

	require.NoError(t, press("Alt+Shift+K"))
	assert.Equal(t, 1, f.server.called("DOM.focus"))
	assert.Equal(t, []string{
		"rawKeyDown Alt 1 ", "rawKeyDown Shift 9 ", "rawKeyDown K 9 ", "keyUp K 9 ", "keyUp Shift 1 ", "keyUp Alt 0 ",
	}, actionKeyEvents(t, f.server), "an Alt chord types nothing")
}

// eval trims the expression's trailing semicolons and blanks, which would end
// the `return (...)` that binds an element, and reports a throw as an action
// error.
func TestActEvalTrimsTheExpressionAndBindsTheElement(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-eval", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{
		evaluate: map[string]any{
			"6*7": map[string]any{"result": map[string]any{"type": "number", "value": 42}},
			"boom()": map[string]any{
				"result":           map[string]any{"type": "object", "subtype": "error"},
				"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "subtype": "error", "description": "ReferenceError: boom is not defined"}},
			},
		},
		functions: map[string][]any{"async function() { const el = this; return (el.id\n); }": {"save"}},
	})
	eval := func(expression string, element *leapmuxv1.BrowserLocator) (string, error) {
		resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{Expression: expression, Element: element}}}, ActionOptions{})
		return resp.GetEvalJson(), err
	}

	got, err := eval("  6*7;; \n\t", nil)
	require.NoError(t, err)
	assert.Equal(t, "42", got)
	evaluated := f.server.callLog("Runtime.evaluate")
	var p struct {
		Expression    string `json:"expression"`
		ReturnByValue bool   `json:"returnByValue"`
		AwaitPromise  bool   `json:"awaitPromise"`
		UserGesture   bool   `json:"userGesture"`
		Timeout       int64  `json:"timeout"`
	}
	require.NoError(t, json.Unmarshal(evaluated[len(evaluated)-1].params, &p))
	assert.Equal(t, "6*7", p.Expression)
	assert.True(t, p.ReturnByValue && p.AwaitPromise && p.UserGesture)
	assert.Equal(t, evalTimeout.Milliseconds(), p.Timeout, "the page stops the script after evalTimeout")

	got, err = eval("el.id;", selectorLocator("#save"))
	require.NoError(t, err)
	assert.Equal(t, `"save"`, got)
	target.mu.Lock()
	assert.Equal(t, 1, target.calls["async function() { const el = this; return (el.id\n); }"], "the element's function holds the trimmed expression")
	target.mu.Unlock()

	_, err = eval("boom()", nil)
	requireActionErrorMessage(t, err, "the expression threw: ReferenceError: boom is not defined")
}

func TestEvalCallErrorReportsTheTimeout(t *testing.T) {
	t.Parallel()
	expired, cancel := context.WithCancelCause(t.Context())
	cancel(errEvalTimeout)
	requireActionErrorMessage(t, evalCallError(context.Canceled, expired), "the expression did not finish within 30s")

	live := t.Context()
	cause := errors.New("Target closed")
	assert.Same(t, cause, evalCallError(cause, live), "an error of a live context passes as it is")
	canceled, cancelNow := context.WithCancel(t.Context())
	cancelNow()
	assert.Same(t, cause, evalCallError(cause, canceled), "a canceled context is not a timeout")
}

// history refuses a step with no page there, stops a load, and goes back to
// the entry before the current one, waiting for its commit.
func TestActHistoryStepsThroughTheNavigationHistory(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-history", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	history := func(step leapmuxv1.BrowserHistoryStep) (*leapmuxv1.ActOnBrowserResponse, error) {
		return s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: step}}, ActionOptions{})
	}

	_, err := history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK)
	requireActionErrorMessage(t, err, "the page has no earlier page to go back to")
	_, err = history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD)
	requireActionErrorMessage(t, err, "the page has no later page to go forward to")
	assert.Zero(t, f.server.called("Page.navigateToHistoryEntry"))

	_, err = history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP)
	require.NoError(t, err)
	assert.Equal(t, 1, f.server.called("Page.stopLoading"))

	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		return map[string]any{"currentIndex": 1, "entries": []any{
			map[string]any{"id": 11, "url": "https://a.example/", "title": "A", "userTypedURL": "https://a.example/", "transitionType": "typed"},
			map[string]any{"id": 12, "url": "https://b.example/", "title": "B", "userTypedURL": "https://b.example/", "transitionType": "typed"},
		}}, nil
	})
	f.server.hook("Page.navigateToHistoryEntry", func(json.RawMessage) (any, error) {
		go func() {
			f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
				"id": "frame-1", "loaderId": "loader-back", "url": "https://a.example/", "securityOrigin": "https://a.example", "mimeType": "text/html",
			}})
			f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{"frameId": "frame-1", "loaderId": "loader-back", "name": "DOMContentLoaded", "timestamp": 1})
		}()
		return nil, nil
	})
	resp, err := history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK)
	require.NoError(t, err)
	entries := f.server.callLog("Page.navigateToHistoryEntry")
	require.Len(t, entries, 1)
	assert.JSONEq(t, `{"entryId":11}`, string(entries[0].params), "back goes to the entry before the current one")
	assert.True(t, resp.GetEffects().GetNavigated())
	assert.Equal(t, "https://a.example/", resp.GetTarget().GetUrl())

	_, err = history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD)
	requireActionErrorMessage(t, err, "the page has no later page to go forward to")
}

// A navigation or a reload whose commit never comes ends at the 30 s load
// timeout without an error: the effects say that nothing navigated.
func TestActReloadThatNeverCommitsEndsAtTheLoadTimeout(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-reload", "")
	f.open(s)
	got, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD}})
	require.NoError(t, got.err)
	assert.Equal(t, []actionTimer{{"load", navigationTimeout}, {"effects", effectsLimit}, {"effects-quiet", effectsQuiet}}, timers)
	assert.Equal(t, 1, f.server.called("Page.reload"))
	assert.False(t, got.resp.GetEffects().GetNavigated())
}

// A navigation that Chromium refuses fails with Chromium's error, and one
// within the document, which has no loader, waits for no load.
func TestActNavigateReportsAFailedLoadAndSkipsTheWaitOfAFragment(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-navigate", "")
	f.open(s)
	f.server.hook("Page.navigate", func(params json.RawMessage) (any, error) {
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		if strings.Contains(p.URL, "nowhere") {
			return map[string]any{"frameId": "frame-1", "loaderId": "loader-x", "errorText": "net::ERR_NAME_NOT_RESOLVED"}, nil
		}
		return map[string]any{"frameId": "frame-1"}, nil
	})

	got, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, navigate("https://nowhere.example/"))
	requireActionErrorMessage(t, got.err, "https://nowhere.example/ did not load: net::ERR_NAME_NOT_RESOLVED")
	assert.Empty(t, timers, "a refused navigation waits for nothing")

	got, timers = actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, navigate("https://example.com/#section"))
	require.NoError(t, got.err)
	assert.Equal(t, []actionTimer{{"effects", effectsLimit}, {"effects-quiet", effectsQuiet}}, timers, "no load timeout for a fragment")
}

func TestValidateViewportLimits(t *testing.T) {
	t.Parallel()
	for _, v := range []*leapmuxv1.BrowserViewport{
		{Width: contracts.BrowserViewportMinSizePx, Height: contracts.BrowserViewportMinSizePx},
		{Width: contracts.BrowserViewportMaxSizePx, Height: contracts.BrowserViewportMaxSizePx},
		{Width: 800, Height: 600, DeviceScaleFactor: 1},
		{Width: 800, Height: 600, DeviceScaleFactor: contracts.BrowserViewportMaxDeviceScaleFactor},
		{Width: 800, Height: 600, DeviceScaleFactor: 2.5},
	} {
		assert.NoError(t, validateViewport(v), "%v", v)
	}
	for _, v := range []*leapmuxv1.BrowserViewport{
		{Width: contracts.BrowserViewportMinSizePx - 1, Height: 600},
		{Width: 800, Height: contracts.BrowserViewportMinSizePx - 1},
		{Width: contracts.BrowserViewportMaxSizePx + 1, Height: 600},
		{Width: 800, Height: contracts.BrowserViewportMaxSizePx + 1},
		{Width: -800, Height: 600},
		{},
		{Width: 800, Height: 600, DeviceScaleFactor: 0.5},
		{Width: 800, Height: 600, DeviceScaleFactor: contracts.BrowserViewportMaxDeviceScaleFactor + 0.5},
		{Width: 800, Height: 600, DeviceScaleFactor: -1},
		{Width: 800, Height: 600, DeviceScaleFactor: math.NaN()},
	} {
		var argErr *ArgumentError
		assert.ErrorAs(t, validateViewport(v), &argErr, "%v", v)
	}
}

func TestDialogNoun(t *testing.T) {
	t.Parallel()
	for kind, noun := range map[leapmuxv1.BrowserDialogKind]string{
		leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT:         "alert",
		leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM:       "confirm dialog",
		leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_PROMPT:        "prompt",
		leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_BEFORE_UNLOAD: "leave-page dialog",
		leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_UNSPECIFIED:   "dialog",
	} {
		assert.Equal(t, noun, dialogNoun(kind), "%v", kind)
	}
}

// The guards of a page let an action run when the URL starts with the
// expected prefix, and refuse every action but the answer while a dialog is
// open, reporting the kind of dialog.
func TestActPageGuardsPassAMatchingPrefixAndIdentifyTheDialog(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-guard-prefix", "")
	f.open(s)
	user := Actor{User: true}
	req := navigate("https://example.com/next")
	req.ExpectUrlPrefix = "about:"
	_, err := s.Act(t.Context(), user, req, ActionOptions{})
	require.NoError(t, err, "about:blank starts with about:")
	assert.Equal(t, 1, f.server.called("Page.navigate"))

	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"url": "https://example.com/next", "message": "Leave site?", "type": "beforeunload", "hasBrowserHandler": false, "defaultPrompt": ""})
	eventually(t, "the dialog", func() bool { return p1.Dialog() != nil })
	_, err = s.Act(t.Context(), user, navigate("https://example.com/"), ActionOptions{})
	requireActionRefused(t, err, "a JavaScript leave-page dialog is open on the page")
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: false}}}, ActionOptions{})
	require.NoError(t, err)
	answers := f.server.callLog("Page.handleJavaScriptDialog")
	require.Len(t, answers, 1)
	assert.JSONEq(t, `{"accept":false}`, string(answers[0].params), "a dismissal sends accept false")
}

func TestActAnswerWithNoDialogOpenFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-no-dialog", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Dialog{Dialog: &leapmuxv1.BrowserDialogAnswer{Accept: true}}}, ActionOptions{})
	requireActionErrorMessage(t, err, "no JavaScript dialog is open on the page")
	assert.Zero(t, f.server.called("Page.handleJavaScriptDialog"))
}

// A tab holds at most MaxPages pages: the next `page new` is refused before
// the browser creates a target.
func TestActPageNewStopsAtMaxPages(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-max-pages", "")
	f.open(s)
	for len(s.Pages()) < MaxPages {
		_, err := s.openPage(t.Context(), "", false)
		require.NoError(t, err)
	}
	created := f.server.called("Target.createTarget")
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, ActionOptions{})
	var limit *LimitError
	require.ErrorAs(t, err, &limit)
	assert.Equal(t, fmt.Sprintf("a browser tab holds at most %d pages; close one first", MaxPages), limit.Message)
	assert.Equal(t, created, f.server.called("Target.createTarget"), "no target is created past the limit")
	assert.Len(t, s.Pages(), MaxPages)
}

// A ref of an out-of-process iframe resolves on the iframe's own session,
// whose positions are in the iframe's viewport: the action adds the iframe's
// place in the page, and hit-tests in the iframe's own coordinates.
func TestActOnARefOfAnOutOfProcessFrameAddsTheFrameOffset(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-oopif-ref", "")
	f.open(s)
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(10, 10, 20, 20)}}})
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 9}, nil
	})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		quad := boxQuad(100, 50, 300, 200)
		return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 300, "height": 200}}, nil
	})
	f.server.hook("DOM.getNodeForLocation", func(raw json.RawMessage) (any, error) {
		var location struct {
			X int `json:"x"`
		}
		if err := json.Unmarshal(raw, &location); err != nil {
			return nil, err
		}
		if location.X == 120 {
			return map[string]any{"backendNodeId": 9, "frameId": "frame-1"}, nil
		}
		return map[string]any{"backendNodeId": 77, "frameId": "frame-oopif"}, nil
	})

	ref := s.refs.Assign(NodeRef{PageID: "p1", SessionID: "oopif-session", FrameID: "frame-oopif", LoaderID: "loader-oopif", BackendNodeID: 42, Role: "button", Name: "Pay"})

	_, err := s.Act(t.Context(), Actor{User: true}, clickRequestAt(&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}}), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []actionMouseEvent{
		{Type: "mouseMoved", X: 120, Y: 70, Button: "none"},
		{Type: "mousePressed", X: 120, Y: 70, Button: "left", Buttons: 1, ClickCount: 1},
		{Type: "mouseReleased", X: 120, Y: 70, Button: "left", ClickCount: 1},
	}, actionMouseEvents(t, f.server, 0), "the click lands at the box's center in the page")
	hits := f.server.callLog("DOM.getNodeForLocation")
	require.NotEmpty(t, hits)
	for _, hit := range hits {
		if hit.sessionID == "oopif-session" {
			assert.JSONEq(t, `{"x":20,"y":20,"includeUserAgentShadowDOM":true}`, string(hit.params))
		} else {
			assert.Equal(t, pageOf(t, s, "p1").sessionID, hit.sessionID)
			assert.JSONEq(t, `{"x":120,"y":70,"includeUserAgentShadowDOM":true}`, string(hit.params))
		}
	}
	for _, c := range f.server.callLog("DOM.getFrameOwner", "DOM.getBoxModel") {
		assert.Equal(t, pageOf(t, s, "p1").sessionID, c.sessionID, "the page's session places the iframe")
	}
	var syncedSessions []string
	for _, c := range f.server.callLog("Runtime.evaluate") {
		if strings.Contains(string(c.params), "requestAnimationFrame") {
			syncedSessions = append(syncedSessions, c.sessionID)
		}
	}
	assert.Contains(t, syncedSessions, "oopif-session", "scroll syncs the OOPIF compositor before pointer dispatch")
	assert.Contains(t, syncedSessions, pageOf(t, s, "p1").sessionID, "scroll syncs the top-level page compositor before pointer dispatch")
	resolved := f.server.callLog("DOM.resolveNode")
	require.NotEmpty(t, resolved)
	assert.Equal(t, "oopif-session", resolved[0].sessionID)
	var refResolution struct {
		BackendNodeID      int64 `json:"backendNodeId"`
		ExecutionContextID int64 `json:"executionContextId"`
	}
	require.NoError(t, json.Unmarshal(resolved[0].params, &refResolution))
	assert.Equal(t, int64(42), refResolution.BackendNodeID)
	assert.Positive(t, refResolution.ExecutionContextID, "the Worker resolves the node in its isolated world")
}

// A ref acts only on the page that holds it, and a ref whose node is gone is
// stale.
func TestActOnARefOfAnotherPageOrAGoneNodeFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-ref-page", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW}}}, ActionOptions{})
	require.NoError(t, err)
	p1 := pageOf(t, s, "p1")
	loader, _ := s.refs.FrameLoader("frame-1")
	ref := s.refs.Assign(NodeRef{PageID: "p1", SessionID: p1.sessionID, FrameID: "frame-1", LoaderID: loader, BackendNodeID: 42})

	req := clickRequestAt(&leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: "@" + ref}})
	req.Target = &leapmuxv1.BrowserTarget{PageId: "p2"}
	_, err = s.Act(t.Context(), Actor{User: true}, req, ActionOptions{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, ref+" is on page p1, not on page p2", notFound.Message)

	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return nil, errors.New("No node with given id found")
	})
	req.Target = &leapmuxv1.BrowserTarget{PageId: "p1"}
	_, err = s.Act(t.Context(), Actor{User: true}, req, ActionOptions{})
	require.ErrorIs(t, err, ErrStaleRef)
	assert.True(t, strings.HasPrefix(err.Error(), ref+": "), err.Error())
	assert.Empty(t, actionMouseEvents(t, f.server, 0))
}

func TestActorCallerKey(t *testing.T) {
	t.Parallel()
	assert.Equal(t, UserCaller, Actor{User: true}.CallerKey())
	assert.Equal(t, UserCaller, Actor{User: true, AgentTabID: "agent-tab"}.CallerKey(), "the user is the user whatever the tab")
	assert.Equal(t, "agent:agent-tab", Actor{AgentTabID: "agent-tab"}.CallerKey())
	assert.Equal(t, "agent:", Actor{}.CallerKey(), "an agent with no tab has a key of its own")
	assert.NotEqual(t, Actor{User: true}.CallerKey(), Actor{AgentTabID: "user"}.CallerKey(), "no agent's tab id turns its key into the user's")
}

// A selector that the page cannot parse is an argument error, and one that
// matches nothing is not found; neither reaches the element's checks.
func TestActOnASelectorThatIsInvalidOrMatchesNothing(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-selector", "")
	f.open(s)
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &p)
		if p.Expression == `document.querySelector("##bad")` {
			return map[string]any{
				"result":           map[string]any{"type": "object", "subtype": "error"},
				"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0, "exception": map[string]any{"type": "object", "subtype": "error", "description": "SyntaxError: '##bad' is not a valid selector."}},
			}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "subtype": "null", "value": nil}}, nil
	})

	_, err := s.Act(t.Context(), Actor{User: true}, clickRequestAt(selectorLocator("##bad")), ActionOptions{})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.Equal(t, "the selector ##bad is not valid: SyntaxError: '##bad' is not a valid selector.", argErr.Message)

	_, err = s.Act(t.Context(), Actor{User: true}, clickRequestAt(selectorLocator(`a[title="x"]`)), ActionOptions{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, `no element of the page matches the selector a[title="x"]`, notFound.Message)
	evaluated := f.server.callLog("Runtime.evaluate")
	require.NotEmpty(t, evaluated)
	var lookup struct {
		Expression string `json:"expression"`
		ContextID  int64  `json:"contextId"`
	}
	require.NoError(t, json.Unmarshal(evaluated[len(evaluated)-1].params, &lookup))
	assert.Equal(t, `document.querySelector("a[title=\"x\"]")`, lookup.Expression)
	assert.Positive(t, lookup.ContextID, "the selector runs in LeapMux's world")
	assert.Zero(t, f.server.called("DOM.scrollIntoViewIfNeeded"), "no element, no checks")
	assert.Empty(t, actionMouseEvents(t, f.server, 0))
}

// An action that needs an element takes the element at a point: the node of
// the browser's hit test there. A point with no node is not found.
func TestActOnTheElementAtAPoint(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-element-at", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{functions: map[string][]any{fileInputFn: {map[string]any{"file": true}}}})
	upload := func(x, y float64) error {
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Upload{Upload: &leapmuxv1.BrowserUploadAction{
			Locator: pointLocator(x, y), Paths: []string{"/a.txt"},
		}}}, ActionOptions{})
		return err
	}
	require.NoError(t, upload(12.7, 30.2))
	hits := f.server.callLog("DOM.getNodeForLocation")
	require.Len(t, hits, 1)
	assert.JSONEq(t, `{"x":12,"y":30,"includeUserAgentShadowDOM":true}`, string(hits[0].params), "the hit test takes whole CSS px")
	given := f.server.callLog("DOM.setFileInputFiles")
	require.Len(t, given, 1)
	assert.JSONEq(t, `{"files":["/a.txt"],"objectId":"node-77"}`, string(given[0].params), "the files go to the node at the point")

	target.mu.Lock()
	target.hitFails = true
	target.mu.Unlock()
	err := upload(5, 6)
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	assert.Equal(t, "no element is at 5,6", notFound.Message)
	assert.Len(t, f.server.callLog("DOM.setFileInputFiles"), 1)
}

func TestActKeepsThePageWhenChromiumRefusesToCloseIt(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-failed-close", "")
	f.open(s)
	user := Actor{User: true}
	_, err := s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW},
	}}, ActionOptions{})
	require.NoError(t, err)
	f.server.hook("Target.closeTarget", func(json.RawMessage) (any, error) {
		return nil, errors.New("the target refused to close")
	})
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, PageId: "p2"},
	}}, ActionOptions{})
	require.ErrorContains(t, err, "the target refused to close")
	assert.Len(t, s.Pages(), 2)
	assert.Equal(t, "p2", s.ActivePageID())
}

func TestActGuardsThePageSpecifiedInTheCloseAction(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-close-url-guard", "")
	f.open(s)
	user := Actor{User: true}
	_, err := s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW, Url: "https://example.com/second"},
	}}, ActionOptions{})
	require.NoError(t, err)
	require.Equal(t, "p2", s.ActivePageID())
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{
		ExpectUrlPrefix: "https://example.com/second",
		Action: &leapmuxv1.ActOnBrowserRequest_Page{
			Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE, PageId: "p1"},
		},
	}, ActionOptions{})
	requireActionRefused(t, err, "the page is at about:blank")
	assert.Len(t, s.Pages(), 2)
	assert.Zero(t, f.server.called("Target.closeTarget"))
}

func TestActRestoresPageMetricsWhenAViewportUpdateFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-viewport-rollback", "")
	f.open(s)
	user := Actor{User: true}
	_, err := s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW},
	}}, ActionOptions{})
	require.NoError(t, err)
	original := s.State().GetViewport()
	before := len(f.server.callLog("Emulation.setDeviceMetricsOverride"))
	var requests atomic.Int32
	f.server.hook("Emulation.setDeviceMetricsOverride", func(json.RawMessage) (any, error) {
		if requests.Add(1) == 2 {
			return nil, errors.New("the second page rejected its viewport")
		}
		return nil, nil
	})
	_, err = s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Viewport{
		Viewport: &leapmuxv1.BrowserViewport{Width: 900, Height: 600},
	}}, ActionOptions{})
	require.ErrorContains(t, err, "the second page rejected its viewport")
	assert.Equal(t, original, s.State().GetViewport())
	calls := f.server.callLog("Emulation.setDeviceMetricsOverride")[before:]
	require.GreaterOrEqual(t, len(calls), 3, "the first page must receive the original metrics")
	first := pageOf(t, s, "p1").sessionID
	var widths []int32
	for _, call := range calls {
		if call.sessionID == first {
			var params struct {
				Width int32 `json:"width"`
			}
			require.NoError(t, json.Unmarshal(call.params, &params))
			widths = append(widths, params.Width)
		}
	}
	assert.Equal(t, []int32{900, original.GetWidth()}, widths)
}

func TestActReleasesTheMouseAfterADragMoveFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-broken-drag", "")
	f.open(s)
	f.server.hook("Input.dispatchMouseEvent", func(params json.RawMessage) (any, error) {
		var event actionMouseEvent
		if err := json.Unmarshal(params, &event); err != nil {
			return nil, err
		}
		if event.Type == "mouseMoved" && event.Buttons != 0 {
			return nil, errors.New("the browser rejected the drag move")
		}
		return nil, nil
	})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{
		Drag: &leapmuxv1.BrowserDragAction{From: pointLocator(10, 10), To: pointLocator(60, 110)},
	}}, ActionOptions{})
	require.ErrorContains(t, err, "the browser rejected the drag move")
	events := actionMouseEvents(t, f.server, 0)
	require.NotEmpty(t, events)
	assert.Equal(t, "mouseReleased", events[len(events)-1].Type)
	assert.Equal(t, 2, f.server.called("Input.setInterceptDrags"))
}

func TestNavigateDoesNotCompleteForAnotherLoader(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-navigation-loader", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-unrelated", "url": "https://example.test/previous", "mimeType": "text/html",
		}})
		f.server.emit(p.sessionID, "Page.lifecycleEvent", map[string]any{
			"frameId": "frame-1", "loaderId": "loader-unrelated", "name": "DOMContentLoaded", "timestamp": 1,
		})
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-requested"}, nil
	})
	got, _ := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, navigate("https://example.test/requested"))
	require.ErrorContains(t, got.err, "the requested document")
}

func TestResolveSelectorRetriesAfterStaleIsolatedWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-stale-selector", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	p.worldCreated(p.sessionID, runtime.EventExecutionContextCreated{
		Context: &runtime.ExecutionContextDescription{
			ID:       999,
			UniqueID: "stale-world",
			Name:     isolatedWorldName,
			AuxData:  json.RawMessage(`{"frameId":"frame-1"}`),
		},
	})
	var calls atomic.Int32
	f.server.hook("Runtime.evaluate", func(raw json.RawMessage) (any, error) {
		var params runtime.EvaluateParams
		_ = json.Unmarshal(raw, &params)
		if !strings.HasPrefix(params.Expression, "document.querySelector(") {
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		}
		if calls.Add(1) == 1 {
			assert.Equal(t, runtime.ExecutionContextID(999), params.ContextID)
			return nil, &cdpconn.Error{Code: -32000, Message: "Cannot find context with specified id"}
		}
		assert.NotEqual(t, runtime.ExecutionContextID(999), params.ContextID)
		return map[string]any{"result": map[string]any{"type": "object", "objectId": "obj-dl"}}, nil
	})
	el, err := p.resolveSelector(t.Context(), "#dl", false)
	require.NoError(t, err)
	assert.Equal(t, runtime.RemoteObjectID("obj-dl"), el.objectID)
	assert.Equal(t, int32(2), calls.Load())
}

func TestEvalJSONPreviewHandlesInvalidUTF8ContinuationBytes(t *testing.T) {
	t.Parallel()
	bad := strings.Repeat("\x80", maxEvalJSON+100)
	got := evalJSONPreview(bad, "", "")
	assert.LessOrEqual(t, len(got), maxEvalJSON)
	assert.True(t, json.Valid([]byte(got)))
}

func TestSetViewportAndRestoreSkipPagesWithOpenDialog(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-viewport-dialog", "")
	f.open(s)
	user := Actor{User: true}
	_, err := s.Act(t.Context(), user, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Page{
		Page: &leapmuxv1.BrowserPageAction{Operation: leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW},
	}}, ActionOptions{})
	require.NoError(t, err)
	p1 := pageOf(t, s, "p1")
	p2 := pageOf(t, s, "p2")

	// Open a JS dialog on p2 so p2.call returns errDialogOpen immediately.
	f.server.emit(p2.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "wait"})
	eventually(t, "dialog recorded on p2", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p2.dialog != nil
	})

	before := len(f.server.callLog("Emulation.setDeviceMetricsOverride"))
	err = s.setViewport(t.Context(), &leapmuxv1.BrowserViewport{Width: 900, Height: 600})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, p2.id)

	calls := f.server.callLog("Emulation.setDeviceMetricsOverride")[before:]
	for _, c := range calls {
		assert.NotEqual(t, p2.sessionID, c.sessionID, "must not send viewport override or rollback to page with open dialog")
	}
	assert.Len(t, calls, 2, "p1 applied then restored")

	// Directly verify restoreViewport skips a page that has an open dialog instead of hanging or suspending.
	s.mu.Lock()
	proc := s.proc
	prev := proto.CloneOf(s.viewport)
	s.mu.Unlock()
	beforeRestore := len(f.server.callLog("Emulation.setDeviceMetricsOverride"))
	origErr := errors.New("boom")
	gotErr := s.restoreViewport(t.Context(), proc, prev, []*Page{p2, p1}, origErr)
	assert.Equal(t, origErr, gotErr)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, s.State().GetStatus())
	restoreCalls := f.server.callLog("Emulation.setDeviceMetricsOverride")[beforeRestore:]
	require.Len(t, restoreCalls, 1)
	assert.Equal(t, p1.sessionID, restoreCalls[0].sessionID)
}

func TestActTypeTextCollapsesCRLFToSingleEnter(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-type-crlf", "")
	f.open(s)
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Type{
			Type: &leapmuxv1.BrowserTypeAction{Text: "a\r\nb"},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	enterDowns := 0
	for _, call := range f.server.callLog("Input.dispatchKeyEvent") {
		var ev struct {
			Type string `json:"type"`
			Key  string `json:"key"`
		}
		require.NoError(t, json.Unmarshal(call.params, &ev))
		if ev.Type == "keyDown" && ev.Key == "Enter" {
			enterDowns++
		}
	}
	assert.Equal(t, 1, enterDowns, "CRLF must dispatch a single Enter key press")
}

func TestActUncheckClicksMixedCheckbox(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-check-mixed", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{
		quads: [][][]float64{{{10, 10, 50, 10, 50, 50, 10, 50}}},
		functions: map[string][]any{
			checkStateFn: {
				map[string]any{"checkable": true, "checked": false, "mixed": true},
				map[string]any{"checkable": true, "checked": false, "mixed": true},
				map[string]any{"checkable": true, "checked": false, "mixed": false},
			},
		},
	})
	_ = target
	got, _ := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Check{
			Check: &leapmuxv1.BrowserCheckAction{Locator: selectorLocator("#mix"), Checked: false},
		},
	})
	require.NoError(t, got.err)
	events := actionMouseEvents(t, f.server, 0)
	pressed := 0
	for _, ev := range events {
		if ev.Type == "mousePressed" {
			pressed++
		}
	}
	assert.Equal(t, 1, pressed, "unchecking a mixed checkbox must click it")
}

func TestActScrollWithElementScrollsIntoViewAndClampsToViewport(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-scroll-clamp", "")
	f.open(s)
	s.mu.Lock()
	s.viewport = &leapmuxv1.BrowserViewport{Width: 800, Height: 600, DeviceScaleFactor: 1}
	s.mu.Unlock()
	scriptActionTarget(f, &actionTarget{
		quads: [][][]float64{{{100, -500, 300, -500, 300, 1500, 100, 1500}}},
	})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Scroll{
			Scroll: &leapmuxv1.BrowserScrollAction{Locator: selectorLocator("#tall"), DeltaY: 120},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, f.server.called("DOM.scrollIntoViewIfNeeded"), "element scroll must scroll element into view first")
	events := actionMouseEvents(t, f.server, 0)
	require.Len(t, events, 1)
	assert.Equal(t, "mouseWheel", events[0].Type)
	assert.InDelta(t, 200, events[0].X, 1e-6)
	assert.GreaterOrEqual(t, events[0].Y, 0.0)
	assert.Less(t, events[0].Y, 600.0)
	assert.InDelta(t, 300, events[0].Y, 1e-6)
}

func TestActDragDispatchesDragOverBeforeDropOnFinalStepIntercept(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-drag-last-step", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	var dragMoves atomic.Int32
	f.server.hook("Input.dispatchMouseEvent", func(params json.RawMessage) (any, error) {
		var ev actionMouseEvent
		_ = json.Unmarshal(params, &ev)
		if ev.Type == "mouseMoved" && ev.Buttons != 0 {
			if dragMoves.Add(1) == dragSteps {
				f.server.emit(p1.sessionID, "Input.dragIntercepted", map[string]any{
					"data": map[string]any{"items": []any{}, "dragOperationsMask": 1},
				})
			}
		}
		return nil, nil
	})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Drag{
			Drag: &leapmuxv1.BrowserDragAction{From: pointLocator(10, 10), To: pointLocator(110, 110)},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	var kinds []string
	for _, call := range f.server.callLog("Input.dispatchDragEvent") {
		var ev struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal(call.params, &ev))
		kinds = append(kinds, ev.Type)
	}
	assert.Equal(t, []string{"dragEnter", "dragOver", "drop"}, kinds)
}

func TestWithActionLockExemptActionNotCanceledOnUserTakeover(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-exempt-takeover", "agent-tab")
	f.open(s)
	var innerCtxErr error
	err := s.withActionLock(t.Context(), Actor{AgentTabID: "agent-tab"}, true, func(actx context.Context) error {
		s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
		innerCtxErr = actx.Err()
		return nil
	})
	require.NoError(t, err)
	assert.NoError(t, innerCtxErr, "exempt action must not set agentCancel")
}

func TestActEvalElementTrimsCRLFAndTerminatesOnTimeout(t *testing.T) {
	t.Parallel()
	t.Run("trims trailing CRLF and semicolons", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-eval-crlf", "")
		f.open(s)
		var decl string
		f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "el-1"}}, nil
		})
		f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
			var p struct {
				FunctionDeclaration string `json:"functionDeclaration"`
			}
			_ = json.Unmarshal(params, &p)
			decl = p.FunctionDeclaration
			return map[string]any{"result": map[string]any{"type": "string", "value": "btn"}}, nil
		})
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Eval{
				Eval: &leapmuxv1.BrowserEvalAction{
					Element:    selectorLocator("#btn"),
					Expression: "el.id;\r\n;",
				},
			},
		}, ActionOptions{})
		require.NoError(t, err)
		assert.Equal(t, "async function() { const el = this; return (el.id\n); }", decl)
	})

	t.Run("timeout terminates execution", func(t *testing.T) {
		t.Parallel()
		clock := testutil.NewQuartzMock(t)
		ctx := testutil.DeadlineContext(t)
		f := newSessionFixture(t, clock)
		s := f.session("tab-eval-term", "")
		f.open(s)
		f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "el-1"}}, nil
		})
		started, release := make(chan struct{}), make(chan struct{})
		t.Cleanup(sync.OnceFunc(func() { close(release) }))
		f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
			close(started)
			<-release
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		})
		evalTimer := clock.Trap().AfterFunc("browser", "eval")
		defer evalTimer.Close()
		done, outcome := actInBackground(ctx, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Eval{
				Eval: &leapmuxv1.BrowserEvalAction{
					Element:    selectorLocator("#btn"),
					Expression: "(() => { while (true) {} })()",
				},
			},
		})
		evalTimer.MustWait(ctx).MustRelease(ctx)
		testutil.Receive(t, started, "element eval to start")
		clock.Advance(evalTimeout).MustWait(ctx)
		testutil.Receive(t, done, "element eval to time out")
		var actionErr *ActionError
		require.ErrorAs(t, outcome().err, &actionErr)
		assert.Contains(t, actionErr.Message, "did not finish")
		assert.Equal(t, 1, f.server.called("Runtime.terminateExecution"), "timed-out element eval must terminate execution")
	})
}

func TestActNavigateCompletesAfterImmediateClientSideRedirect(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-nav-redirect", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-requested", "url": "https://example.test/start", "mimeType": "text/html",
		}})
		f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
			"id": "frame-1", "loaderId": "loader-redirect", "url": "https://example.test/final", "mimeType": "text/html",
		}})
		f.server.emit(p.sessionID, "Page.lifecycleEvent", map[string]any{
			"frameId": "frame-1", "loaderId": "loader-redirect", "name": "DOMContentLoaded", "timestamp": 2,
		})
		eventually(t, "redirected document recorded before navigate reply", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			loader, _ := s.refs.FrameLoader(p.mainFrameID)
			return loader == "loader-redirect" && p.lifecycle["DOMContentLoaded"]
		})
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-requested"}, nil
	})
	got, _ := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, navigate("https://example.test/start"))
	require.NoError(t, got.err, "immediate client-side redirect after requested loader must not time out")
	assert.Equal(t, "https://example.test/final", got.resp.GetTarget().GetUrl())
}

func TestActAnswerSelectPopupDismissesOnDialogOpenAndNotFound(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		setupHook func(t *testing.T, f *sessionFixture, p *Page)
		wantErr   func(t *testing.T, err error)
	}{
		{
			name: "dialog opened during select",
			setupHook: func(t *testing.T, f *sessionFixture, p *Page) {
				f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
					f.server.emit(p.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "changed!"})
					eventually(t, "dialog active", func() bool { return p.Dialog() != nil })
					return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{}}}, nil
				})
			},
			wantErr: func(t *testing.T, err error) {
				require.NoError(t, err, "Act treats errDialogOpen from runAction as a dialog effect")
			},
		},
		{
			name: "popup gone returns NotFoundError and dismisses state",
			setupHook: func(_ *testing.T, f *sessionFixture, _ *Page) {
				f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
					return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"error": "popup-gone"}}}, nil
				})
			},
			wantErr: func(t *testing.T, err error) {
				var notFound *NotFoundError
				require.ErrorAs(t, err, &notFound)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-popup-dismiss-"+tc.name, "")
			f.open(s)
			p1 := pageOf(t, s, "p1")
			s.mu.Lock()
			s.popup = &popup{
				page:    p1,
				world:   &world{key: worldKey{sessionID: p1.sessionID}, uniqueID: "u1"},
				localID: "local-1",
				state:   &leapmuxv1.BrowserSelectPopup{PopupId: "pop-1"},
			}
			s.mu.Unlock()
			f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
				return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "sel-1"}}, nil
			})
			tc.setupHook(t, f, p1)
			_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
				Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{
					SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: "pop-1", Indices: []int32{0}},
				},
			}, ActionOptions{})
			tc.wantErr(t, err)
			assert.Nil(t, s.State().GetSelectPopup(), "select popup state must be dismissed")
		})
	}
}

func TestActAnswerSelectPopupMultipleClearAndDismissed(t *testing.T) {
	t.Parallel()
	t.Run("multiple select with empty values clears selection", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-popup-multi-clear", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		s.mu.Lock()
		s.popup = &popup{
			page:    p1,
			world:   &world{key: worldKey{sessionID: p1.sessionID}, uniqueID: "u1"},
			localID: "local-1",
			state:   &leapmuxv1.BrowserSelectPopup{PopupId: "pop-1", Multiple: true},
		}
		s.mu.Unlock()
		f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
			return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "sel-1"}}, nil
		})
		var gotIndices json.RawMessage
		var gotByIndex json.RawMessage
		var called atomic.Int32
		f.server.hook("Runtime.callFunctionOn", func(raw json.RawMessage) (any, error) {
			var p struct {
				FunctionDeclaration string `json:"functionDeclaration"`
				Arguments           []struct {
					Value json.RawMessage `json:"value"`
				} `json:"arguments"`
			}
			require.NoError(t, json.Unmarshal(raw, &p))
			if p.FunctionDeclaration == selectFn {
				called.Add(1)
				if len(p.Arguments) > 0 {
					gotIndices = p.Arguments[0].Value
				}
				if len(p.Arguments) > 1 {
					gotByIndex = p.Arguments[1].Value
				}
			}
			return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{}}}, nil
		})
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{
				SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: "pop-1", Indices: nil, Dismissed: false},
			},
		}, ActionOptions{})
		require.NoError(t, err)
		assert.Equal(t, int32(1), called.Load(), "clearing a multi-select must invoke selectFn")
		assert.JSONEq(t, `[]`, string(gotIndices), "indices argument must be an empty JSON array, not null")
		assert.JSONEq(t, `true`, string(gotByIndex), "popup selection must select by 0-based index")
		assert.Nil(t, s.State().GetSelectPopup())
	})

	t.Run("dismissed closes multiple select without invoking selectFn", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-popup-multi-dismiss", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		s.mu.Lock()
		s.popup = &popup{
			page:    p1,
			world:   &world{key: worldKey{sessionID: p1.sessionID}, uniqueID: "u1"},
			localID: "local-1",
			state:   &leapmuxv1.BrowserSelectPopup{PopupId: "pop-1", Multiple: true},
		}
		s.mu.Unlock()
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{
				SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: "pop-1", Indices: []int32{0}, Dismissed: true},
			},
		}, ActionOptions{})
		require.NoError(t, err)
		assert.Zero(t, f.server.called("Runtime.callFunctionOn"), "dismissed popup must not mutate the <select>")
		assert.Nil(t, s.State().GetSelectPopup())
	})
}

func TestHistoryBackSameDocDoesNotOverflowEventQueue(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-history-samedoc-flood", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{
		"frame": map[string]any{"id": "frame-1", "loaderId": "loader-1", "url": "https://example.test/doc#s2"},
	})
	eventually(t, "initial url recorded", func() bool { return p1.URL() == "https://example.test/doc#s2" })

	f.server.hook("Page.getNavigationHistory", func(json.RawMessage) (any, error) {
		return map[string]any{
			"currentIndex": 1,
			"entries": []map[string]any{
				{"id": 1, "url": "https://example.test/doc#s1"},
				{"id": 2, "url": "https://example.test/doc#s2"},
			},
		}, nil
	})
	bulk := strings.Repeat("x", 1<<20)
	f.server.hook("Page.navigateToHistoryEntry", func(json.RawMessage) (any, error) {
		// Emit >32 MiB of events while Page.loop drains p.events concurrently.
		// An ad-hoc EventStream subscribed before NavigateToHistoryEntry is
		// never drained until waitForLoad runs, so it overflows 32 MiB and
		// kills the CDP connection.
		for i := range 36 {
			f.server.emit(p1.sessionID, "Fake.bulk", map[string]any{"data": bulk})
			if i%4 == 3 {
				wantSeq := uint64(i/4 + 1)
				f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", map[string]any{
					"type": "log",
					"args": []map[string]any{{"type": "string", "value": fmt.Sprintf("sync-%d", wantSeq)}},
				})
				eventually(t, "page event loop drained chunk", func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return p1.console.lastSeq() >= wantSeq
				})
			}
		}
		f.server.emit(p1.sessionID, "Page.navigatedWithinDocument", map[string]any{
			"frameId": "frame-1",
			"url":     "https://example.test/doc#s1",
		})
		return map[string]any{}, nil
	})

	resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_History{
			History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK,
		},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "https://example.test/doc#s1", resp.GetTarget().GetUrl())
}

func TestNavigateAndWaitWaitsForPageEventLoopCommit(t *testing.T) {
	t.Parallel()
	newManualPage := func(t *testing.T, tabID string) (*sessionFixture, *Session, *Page, *cdpconn.EventStream) {
		t.Helper()
		f := newSessionFixture(t, nil)
		s := f.session(tabID, "")
		f.open(s)
		s.mu.Lock()
		proc := s.proc
		s.mu.Unlock()
		p := newPage(s, proc, 2, "target-manual", "session-manual")
		t.Cleanup(p.stop)
		events := proc.conn.Subscribe(p.sessionID)
		t.Cleanup(events.Close)
		s.mu.Lock()
		p.mainFrameID = "frame-1"
		p.url = AboutBlank
		p.lifecycle["load"] = true
		p.lifecycle["DOMContentLoaded"] = true
		s.mu.Unlock()
		return f, s, p, events
	}

	t.Run("empty stage waits for commit and clears stale load", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		f, s, p, events := newManualPage(t, "tab-nav-order-commit")

		f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
			f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{
				"frame": map[string]any{
					"id": "frame-1", "loaderId": "loader-reopened",
					"url": "https://example.test/reopened", "mimeType": "text/html",
				},
			})
			return map[string]any{"frameId": "frame-1", "loaderId": "loader-reopened"}, nil
		})

		s.mu.Lock()
		baseSubs := len(s.subscribers)
		s.mu.Unlock()

		done := make(chan error, 1)
		go func() {
			done <- p.navigateAndWait(ctx, "https://example.test/reopened", "")
		}()

		navEvent, ok := events.Next(ctx)
		require.True(t, ok, "Page.frameNavigated arrived on the page stream")
		require.Equal(t, "Page.frameNavigated", navEvent.Method)

		// waitForLoad must subscribe and block until p.handle processes navEvent
		// rather than returning early from a separate EventStream while p still
		// holds about:blank's stale lifecycle["load"].
		eventually(t, "navigateAndWait to either subscribe or finish early", func() bool {
			if len(done) > 0 {
				return true
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.subscribers) > baseSubs
		})
		select {
		case err := <-done:
			s.mu.Lock()
			staleLoad := p.lifecycle["load"]
			url := p.url
			s.mu.Unlock()
			t.Fatalf("navigateAndWait returned before Page.handle processed frameNavigated (err=%v, url=%q, staleLoad=%v)", err, url, staleLoad)
		default:
		}

		p.handle(navEvent)
		require.NoError(t, <-done)

		s.mu.Lock()
		assert.Equal(t, "https://example.test/reopened", p.url)
		assert.False(t, p.lifecycle["load"], "frameNavigated must clear about:blank's load before reopenLastPage inspects it")
		s.mu.Unlock()
	})

	t.Run("DOMContentLoaded stage ignores previous document lifecycle", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.DeadlineContext(t)
		f, s, p, events := newManualPage(t, "tab-nav-order-dcl")

		f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
			f.server.emit(p.sessionID, "Page.frameNavigated", map[string]any{
				"frame": map[string]any{
					"id": "frame-1", "loaderId": "loader-next",
					"url": "https://example.test/next", "mimeType": "text/html",
				},
			})
			return map[string]any{"frameId": "frame-1", "loaderId": "loader-next"}, nil
		})

		s.mu.Lock()
		baseSubs := len(s.subscribers)
		s.mu.Unlock()

		done := make(chan error, 1)
		go func() {
			done <- p.navigateAndWait(ctx, "https://example.test/next", "DOMContentLoaded")
		}()

		navEvent, ok := events.Next(ctx)
		require.True(t, ok)
		require.Equal(t, "Page.frameNavigated", navEvent.Method)

		eventually(t, "navigateAndWait to subscribe or finish early", func() bool {
			if len(done) > 0 {
				return true
			}
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.subscribers) > baseSubs
		})
		select {
		case err := <-done:
			t.Fatalf("navigateAndWait returned on previous document's DOMContentLoaded (err=%v)", err)
		default:
		}

		p.handle(navEvent)
		select {
		case err := <-done:
			t.Fatalf("navigateAndWait returned before the new document reached DOMContentLoaded (err=%v)", err)
		default:
		}

		f.server.emit(p.sessionID, "Page.lifecycleEvent", map[string]any{
			"frameId": "frame-1", "loaderId": "loader-next", "name": "DOMContentLoaded", "timestamp": 2,
		})
		dclEvent, ok := events.Next(ctx)
		require.True(t, ok)
		p.handle(dclEvent)
		require.NoError(t, <-done)
		assert.Equal(t, "https://example.test/next", p.URL())
	})

	t.Run("ignores empty and pre-navigation loaders and wraps ring", func(t *testing.T) {
		t.Parallel()
		p := &Page{}
		p.navigations = 1
		p.recordCommittedLoaderLocked("")
		assert.False(t, p.hasCommittedLoaderSinceLocked("", 0))

		p.recordCommittedLoaderLocked("loader-old")
		assert.True(t, p.hasCommittedLoaderSinceLocked("loader-old", 0))
		assert.False(t, p.hasCommittedLoaderSinceLocked("loader-old", 1))

		for i := range committedLoaderHistory {
			p.navigations++
			p.recordCommittedLoaderLocked(cdp.LoaderID(fmt.Sprintf("loader-%d", i)))
		}
		assert.False(t, p.hasCommittedLoaderSinceLocked("loader-old", 0), "oldest slot is overwritten after a full ring wrap")
		assert.True(t, p.hasCommittedLoaderSinceLocked("loader-0", 1))
		assert.True(t, p.hasCommittedLoaderSinceLocked(cdp.LoaderID(fmt.Sprintf("loader-%d", committedLoaderHistory-1)), 1))
	})
}

func TestNavigateDoesNotOverflowEventQueue(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-nav-flood", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	bulk := strings.Repeat("x", 1<<20)
	f.server.hook("Page.navigate", func(json.RawMessage) (any, error) {
		for i := range 36 {
			f.server.emit(p1.sessionID, "Fake.bulk", map[string]any{"data": bulk})
			if i%4 == 3 {
				wantSeq := uint64(i/4 + 1)
				f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", map[string]any{
					"type": "log",
					"args": []map[string]any{{"type": "string", "value": fmt.Sprintf("sync-%d", wantSeq)}},
				})
				eventually(t, "page event loop drained chunk", func() bool {
					s.mu.Lock()
					defer s.mu.Unlock()
					return p1.console.lastSeq() >= wantSeq
				})
			}
		}
		f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{
			"frame": map[string]any{"id": "frame-1", "loaderId": "loader-flood", "url": "https://example.test/flood", "mimeType": "text/html"},
		})
		f.server.emit(p1.sessionID, "Page.lifecycleEvent", map[string]any{
			"frameId": "frame-1", "loaderId": "loader-flood", "name": "DOMContentLoaded", "timestamp": 2,
		})
		return map[string]any{"frameId": "frame-1", "loaderId": "loader-flood"}, nil
	})

	resp, err := s.Act(t.Context(), Actor{User: true}, navigate("https://example.test/flood"), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, "https://example.test/flood", resp.GetTarget().GetUrl())
}

// Element-scoped eval wraps expressions first and retries once as a function
// body when expression parsing throws a JS SyntaxError, while runtime errors
// do not trigger a retry.
func TestEvalElementRetriesAsFunctionBodyOnSyntaxError(t *testing.T) {
	t.Parallel()
	t.Run("retries on ExceptionDetails SyntaxError", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-eval-retry-ex", "")
		f.open(s)
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-1"}}, nil
		})
		var decls []string
		f.server.hook("Runtime.callFunctionOn", func(raw json.RawMessage) (any, error) {
			var p struct {
				FunctionDeclaration string `json:"functionDeclaration"`
			}
			require.NoError(t, json.Unmarshal(raw, &p))
			decls = append(decls, p.FunctionDeclaration)
			if len(decls) == 1 {
				return map[string]any{
					"result": map[string]any{"type": "object"},
					"exceptionDetails": map[string]any{
						"text":      "Uncaught SyntaxError: Unexpected token 'const'",
						"exception": map[string]any{"type": "object", "className": "SyntaxError", "description": "SyntaxError: Unexpected token 'const'"},
					},
				}, nil
			}
			return map[string]any{"result": map[string]any{"type": "string", "value": "multi-stmt-ok"}}, nil
		})
		ref := assignRef(t, s, "button", "Go", 42)
		resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{
				Element:    &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}},
				Expression: "const t = el.textContent; return t;",
			}},
		}, ActionOptions{})
		require.NoError(t, err)
		assert.Equal(t, `"multi-stmt-ok"`, resp.GetEvalJson())
		require.Len(t, decls, 2)
		assert.Contains(t, decls[0], "return (const t = el.textContent; return t")
		assert.NotContains(t, decls[1], "return (const t")
		assert.Contains(t, decls[1], "const t = el.textContent; return t")
	})

	t.Run("retries on protocol SyntaxError", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-eval-retry-proto", "")
		f.open(s)
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-1"}}, nil
		})
		var calls atomic.Int32
		f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
			if calls.Add(1) == 1 {
				return nil, errors.New("SyntaxError: Unexpected token ';'")
			}
			return map[string]any{"result": map[string]any{"type": "number", "value": 7}}, nil
		})
		ref := assignRef(t, s, "button", "Go", 42)
		resp, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{
				Element:    &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}},
				Expression: "return 7;",
			}},
		}, ActionOptions{})
		require.NoError(t, err)
		assert.Equal(t, "7", resp.GetEvalJson())
		assert.Equal(t, int32(2), calls.Load())
	})

	t.Run("does not retry on runtime TypeError", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-eval-no-retry", "")
		f.open(s)
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-1"}}, nil
		})
		var calls atomic.Int32
		f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
			calls.Add(1)
			return map[string]any{
				"result": map[string]any{"type": "object"},
				"exceptionDetails": map[string]any{
					"text":      "Uncaught TypeError",
					"exception": map[string]any{"type": "object", "className": "TypeError", "description": "TypeError: Cannot read properties of null"},
				},
			}, nil
		})
		ref := assignRef(t, s, "button", "Go", 42)
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Eval{Eval: &leapmuxv1.BrowserEvalAction{
				Element:    &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}},
				Expression: "el.missing.prop",
			}},
		}, ActionOptions{})
		var actionErr *ActionError
		require.ErrorAs(t, err, &actionErr)
		assert.Equal(t, int32(1), calls.Load(), "runtime errors must not trigger a body retry")
	})
}

// elementDisabledJS walks shadow hosts when checking aria-disabled and is
// reused across every control-eligibility JS helper.
func TestElementDisabledJSPiercesShadowDOMAndReusedByControls(t *testing.T) {
	t.Parallel()
	assert.Contains(t, elementDisabledJS, "getRootNode().host", "elementDisabledJS must traverse shadow hosts")
	assert.Contains(t, elementDisabledJS, "aria-disabled")
	for _, tc := range []struct {
		name string
		fn   string
	}{
		{"disabledFn", disabledFn},
		{"editableFn", editableFn},
		{"selectFn", selectFn},
		{"fileInputFn", fileInputFn},
		{"readFn", readFn},
	} {
		assert.Contains(t, tc.fn, elementDisabledJS, "%s must reuse elementDisabledJS", tc.name)
	}
}

// When restoreViewport skips a page blocked by a JavaScript dialog, the page
// records pendingViewport and applies it asynchronously after the dialog closes.
// A newer explicit setViewport clears any stale pendingViewport.
func TestRestoreViewportDefersWhileDialogOpenAndAppliesOnClose(t *testing.T) {
	t.Parallel()
	t.Run("applies deferred viewport after dialog closes", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-vp-defer", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		p2, err := s.openPage(t.Context(), AboutBlank, false)
		require.NoError(t, err)

		var mu sync.Mutex
		var appliedDims [][2]int64
		f.server.hook("Emulation.setDeviceMetricsOverride", func(raw json.RawMessage) (any, error) {
			calls := f.server.callLog("Emulation.setDeviceMetricsOverride")
			sess := calls[len(calls)-1].sessionID
			var p struct {
				Width  int64 `json:"width"`
				Height int64 `json:"height"`
			}
			_ = json.Unmarshal(raw, &p)
			if sess == p1.sessionID && p.Width == 900 {
				return map[string]any{}, nil
			}
			if sess == p2.sessionID && p.Width == 900 {
				// A dialog opens on p1 after p1 accepted the new viewport,
				// while p2 fails so setViewport rolls p1 back.
				f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "wait"})
				eventually(t, "p1 dialog open", func() bool { return p1.Dialog() != nil })
				return nil, errors.New("resize failed on p2")
			}
			mu.Lock()
			appliedDims = append(appliedDims, [2]int64{p.Width, p.Height})
			mu.Unlock()
			return map[string]any{}, nil
		})

		_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Viewport{
				Viewport: &leapmuxv1.BrowserViewport{Width: 900, Height: 700, DeviceScaleFactor: 1},
			},
		}, ActionOptions{})
		require.Error(t, err)

		s.mu.Lock()
		pending := proto.CloneOf(p1.pendingViewport)
		s.mu.Unlock()
		require.NotNil(t, pending, "dialog-blocked page must record pendingViewport")
		assert.Equal(t, int32(defaultViewportWidth), pending.GetWidth())
		assert.Equal(t, int32(defaultViewportHeight), pending.GetHeight())

		// Closing the dialog triggers asynchronous viewport restoration.
		f.server.emit(p1.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": true})
		eventually(t, "pendingViewport cleared after dialog close", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return p1.pendingViewport == nil
		})
		mu.Lock()
		got := append([][2]int64(nil), appliedDims...)
		mu.Unlock()
		assert.Contains(t, got, [2]int64{int64(defaultViewportWidth), int64(defaultViewportHeight)})
	})

	t.Run("newer explicit setViewport clears stale pendingViewport", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-vp-clear-pending", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		s.mu.Lock()
		p1.pendingViewport = &leapmuxv1.BrowserViewport{Width: 640, Height: 480, DeviceScaleFactor: 1}
		s.mu.Unlock()

		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Viewport{
				Viewport: &leapmuxv1.BrowserViewport{Width: 1024, Height: 768, DeviceScaleFactor: 1},
			},
		}, ActionOptions{})
		require.NoError(t, err)
		s.mu.Lock()
		pending := p1.pendingViewport
		s.mu.Unlock()
		assert.Nil(t, pending, "successful explicit setViewport must clear pendingViewport")
	})
}

// coveringNode handles hits in another same-process frame by checking
// frame-owner ancestry first, then resolving and describing the covering node
// in its own frame's isolated context without cross-world containsFn calls.
func TestCoveringNodeHandlesCrossFrameHits(t *testing.T) {
	t.Parallel()
	t.Run("iframe element owning hit frame is not considered covered", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-cover-owner", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			return layoutMetricsAnswer(0, 0, 800, 600, 800, 600), nil
		})
		f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 99, "frameId": "child-frame"}, nil
		})
		f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 50}, nil
		})
		f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-iframe"}}, nil
		})
		el := &element{p: p1, sessionID: p1.sessionID, frameID: "frame-1", contextID: 1, objectID: "obj-iframe"}
		covering, err := el.coveringNode(t.Context(), point{x: 10, y: 10})
		require.NoError(t, err)
		assert.Empty(t, covering)
	})

	t.Run("cross-frame covering node resolves in its own frame world without containsFn", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-cover-xframe", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		// Register an isolated world for child-frame.
		f.server.emit(p1.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
			"id": 77, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": "w-child",
			"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "child-frame"},
		}})
		eventually(t, "child-frame world registered", func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return p1.worlds[worldKey{p1.sessionID, 77}] != nil
		})
		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			return layoutMetricsAnswer(0, 0, 800, 600, 800, 600), nil
		})
		f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 99, "frameId": "child-frame"}, nil
		})
		f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 55}, nil
		})
		var resolvedCtxs []runtime.ExecutionContextID
		f.server.hook("DOM.resolveNode", func(raw json.RawMessage) (any, error) {
			var p struct {
				BackendNodeID      cdp.BackendNodeID          `json:"backendNodeId"`
				ExecutionContextID runtime.ExecutionContextID `json:"executionContextId"`
			}
			require.NoError(t, json.Unmarshal(raw, &p))
			resolvedCtxs = append(resolvedCtxs, p.ExecutionContextID)
			if p.BackendNodeID == 55 {
				return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-other-iframe"}}, nil
			}
			return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-cover"}}, nil
		})
		f.server.hook("Runtime.callFunctionOn", func(raw json.RawMessage) (any, error) {
			var p struct {
				ObjectID            string `json:"objectId"`
				FunctionDeclaration string `json:"functionDeclaration"`
			}
			require.NoError(t, json.Unmarshal(raw, &p))
			if p.FunctionDeclaration == containsFn {
				// Only owner ancestry check in e's own world may call containsFn.
				assert.Equal(t, "obj-target", p.ObjectID)
				return map[string]any{"result": map[string]any{"type": "boolean", "value": false}}, nil
			}
			if p.FunctionDeclaration == describeFn {
				assert.Equal(t, "obj-cover", p.ObjectID)
				return map[string]any{"result": map[string]any{"type": "string", "value": "<div class=\"banner\">"}}, nil
			}
			return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
		})
		el := &element{p: p1, sessionID: p1.sessionID, frameID: "frame-1", contextID: 1, objectID: "obj-target"}
		covering, err := el.coveringNode(t.Context(), point{x: 10, y: 10})
		require.NoError(t, err)
		assert.Equal(t, `<div class="banner">`, covering)
		assert.Contains(t, resolvedCtxs, runtime.ExecutionContextID(77), "covering node must resolve in hit.FrameID's world")
	})

	t.Run("falls back to another-frame message when child frame context is unavailable", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s := f.session("tab-cover-fallback", "")
		f.open(s)
		p1 := pageOf(t, s, "p1")
		f.server.hook("Page.getLayoutMetrics", func(json.RawMessage) (any, error) {
			return layoutMetricsAnswer(0, 0, 800, 600, 800, 600), nil
		})
		f.server.hook("DOM.getNodeForLocation", func(json.RawMessage) (any, error) {
			return map[string]any{"backendNodeId": 99, "frameId": "missing-frame"}, nil
		})
		f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
			return nil, errors.New("frame gone")
		})
		f.server.hook("Page.createIsolatedWorld", func(json.RawMessage) (any, error) {
			return nil, errors.New("no such frame")
		})
		el := &element{p: p1, sessionID: p1.sessionID, frameID: "frame-1", contextID: 1, objectID: "obj-target"}
		covering, err := el.coveringNode(t.Context(), point{x: 10, y: 10})
		require.NoError(t, err)
		assert.Equal(t, "an element in another frame", covering)
	})
}

// Duplicate <option> values are selected cleanly by 0-based DOM option index
// without ambiguity errors.
func TestSelectPopupDuplicateValuesSelectsByIndex(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-dup-values", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	payload, err := json.Marshal(map[string]any{
		"popupId":  "dup-1",
		"multiple": false,
		"anchor":   map[string]any{"x": 10, "y": 20, "width": 120, "height": 24},
		"options": []any{
			map[string]any{"index": 0, "value": "same", "label": "First", "selected": true, "disabled": false, "group": ""},
			map[string]any{"index": 1, "value": "same", "label": "Second", "selected": false, "disabled": false, "group": ""},
		},
	})
	require.NoError(t, err)
	f.server.emit(p1.sessionID, "Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": string(payload), "executionContextId": 7})
	pop := waitStateOf(t, s, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil }).GetSelectPopup()
	require.Len(t, pop.GetOptions(), 2)
	assert.Equal(t, int32(0), pop.GetOptions()[0].GetIndex())
	assert.Equal(t, int32(1), pop.GetOptions()[1].GetIndex())

	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "sel-dup"}}, nil
	})
	var gotIndices, gotByIndex json.RawMessage
	f.server.hook("Runtime.callFunctionOn", func(raw json.RawMessage) (any, error) {
		var p struct {
			FunctionDeclaration string `json:"functionDeclaration"`
			Arguments           []struct {
				Value json.RawMessage `json:"value"`
			} `json:"arguments"`
		}
		require.NoError(t, json.Unmarshal(raw, &p))
		if p.FunctionDeclaration == selectFn && len(p.Arguments) >= 2 {
			gotIndices = p.Arguments[0].Value
			gotByIndex = p.Arguments[1].Value
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{}}}, nil
	})
	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{
			SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: pop.GetPopupId(), Indices: []int32{1}},
		},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.JSONEq(t, `[1]`, string(gotIndices))
	assert.JSONEq(t, `true`, string(gotByIndex))
	assert.Nil(t, s.State().GetSelectPopup())
}
