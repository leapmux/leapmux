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

	"github.com/chromedp/cdproto/runtime"
	"github.com/coder/quartz"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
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

func TestActChecksTheControllerAndTheOwner(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-act", "agent-tab")
	owner := Actor{AgentTabID: "agent-tab"}
	user := Actor{User: true}

	_, err := s.Act(t.Context(), user, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgTakeControl)

	_, err = s.Act(t.Context(), owner, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "the owner acts while the agents control")

	for _, stranger := range []Actor{{AgentTabID: "other-agent"}, {}} {
		_, err = s.Act(t.Context(), stranger, navigate(AboutBlank), ActionOptions{})
		requireActionRefused(t, err, msgOtherAgent)
	}

	s.SetBoundAgent("bound-agent")
	_, err = s.Act(t.Context(), Actor{AgentTabID: "bound-agent"}, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "the bound agent acts")

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err = s.Act(t.Context(), owner, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgUserControls)
	_, err = s.Act(t.Context(), user, navigate(AboutBlank), ActionOptions{})
	require.NoError(t, err, "the user acts while the user controls")
}

func TestActAnEmptyOwnerMatchesNoAgent(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-user-made", "")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	_, err := s.Act(t.Context(), Actor{}, navigate(AboutBlank), ActionOptions{})
	requireActionRefused(t, err, msgOtherAgent)
	assert.False(t, s.AgentMayUse(""))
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
	select {
	case err := <-done:
		requireActionRefused(t, err, msgUserTookControl)
	case <-time.After(30 * time.Second):
		t.Fatal("the agent's action did not end")
	}
}

func TestActTakingControlDuringEffectsRefusesTheAgentsAction(t *testing.T) {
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
		requireActionRefused(t, got.err, msgUserTookControl)
		assert.Nil(t, got.resp)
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
	assert.Equal(t, &leapmuxv1.BrowserViewport{Width: 390, Height: 844, DeviceScaleFactor: 1}, s.State().GetViewport())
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

// driveActionTimers moves the mock clock to each timer that the session arms,
// one at a time, until done closes, and returns the timers in order. The
// overall limit of an action's effects starts beside its quiet timer, which
// ends the wait first, so the clock never moves to the limit.
func driveActionTimers(t *testing.T, ctx context.Context, clock *quartz.Mock, done <-chan struct{}) []actionTimer {
	t.Helper()
	trap := clock.Trap().NewTimer("browser")
	defer trap.Close()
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
			return timers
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

	done, outcome := actInBackground(ctx, s, Actor{User: true}, clickRequestAt(selectorLocator("#save")))
	timers := driveActionTimers(t, ctx, clock, done)
	require.NoError(t, outcome().err)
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

			done, outcome := actInBackground(ctx, s, Actor{User: true}, clickRequestAt(selectorLocator("#save")))
			timers := driveActionTimers(t, ctx, clock, done)
			requireActionErrorMessage(t, outcome().err, "the element is not actionable: "+tc.reason)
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
		done, outcome := actInBackground(ctx, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: text, DelayMs: delay}}})
		timers := driveActionTimers(t, ctx, clock, done)
		require.NoError(t, outcome().err)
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
	assert.Equal(t, evalTimeout.Milliseconds(), p.Timeout, "the page stops the script after 10 s")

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
	requireActionErrorMessage(t, evalCallError(context.Canceled, expired), "the expression did not finish within 10s")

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
	done, outcome := actInBackground(ctx, s, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD}})
	timers := driveActionTimers(t, ctx, clock, done)
	got := outcome()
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

	done, outcome := actInBackground(ctx, s, Actor{User: true}, navigate("https://nowhere.example/"))
	timers := driveActionTimers(t, ctx, clock, done)
	requireActionErrorMessage(t, outcome().err, "https://nowhere.example/ did not load: net::ERR_NAME_NOT_RESOLVED")
	assert.Empty(t, timers, "a refused navigation waits for nothing")

	done, outcome = actInBackground(ctx, s, Actor{User: true}, navigate("https://example.com/#section"))
	timers = driveActionTimers(t, ctx, clock, done)
	require.NoError(t, outcome().err)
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
	s.mu.Lock()
	loader := p1.frames["frame-1"]
	s.mu.Unlock()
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
	done, outcome := actInBackground(ctx, s, Actor{User: true}, navigate("https://example.test/requested"))
	driveActionTimers(t, ctx, clock, done)
	require.ErrorContains(t, outcome().err, "the requested document")
}
