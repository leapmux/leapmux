package browser

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/runtime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

func emitWorld(f *sessionFixture, p *Page, contextID int, uniqueID string) {
	f.server.emit(p.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": contextID, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": uniqueID,
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "frame-1"},
	}})
}

func emitSelectReport(f *sessionFixture, p *Page, contextID int, popupID string) {
	payload, _ := json.Marshal(map[string]any{
		"popupId": popupID, "multiple": false,
		"anchor": map[string]any{"x": 10, "y": 20, "width": 120, "height": 24},
		"options": []any{
			map[string]any{"index": 0, "value": "r", "label": "Red", "selected": true, "disabled": false, "group": ""},
			map[string]any{"index": 1, "value": "b", "label": "Blue", "selected": false, "disabled": false, "group": "Cool"},
		},
	})
	f.server.emit(p.sessionID, "Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": string(payload), "executionContextId": contextID})
}

func TestIsolatedWorldInstallsTheBindingBeforeTheScript(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var order []string
	for _, method := range []string{"Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument"} {
		f.server.hook(method, func(params json.RawMessage) (any, error) {
			f.mu.Lock()
			order = append(order, method)
			f.mu.Unlock()
			if method == "Page.addScriptToEvaluateOnNewDocument" {
				var p struct {
					WorldName      string `json:"worldName"`
					RunImmediately bool   `json:"runImmediately"`
					Source         string `json:"source"`
				}
				_ = json.Unmarshal(params, &p)
				assert.Equal(t, isolatedWorldName, p.WorldName, "the script never runs in the page's own world")
				assert.True(t, p.RunImmediately)
				assert.Contains(t, p.Source, selectBinding)
				return map[string]any{"identifier": "1"}, nil
			}
			var p struct {
				Name                 string `json:"name"`
				ExecutionContextName string `json:"executionContextName"`
			}
			_ = json.Unmarshal(params, &p)
			assert.Equal(t, selectBinding, p.Name)
			assert.Equal(t, isolatedWorldName, p.ExecutionContextName, "the binding exists in LeapMux's world only")
			return nil, nil
		})
	}
	s := f.session("tab-world", "")
	f.open(s)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument"}, order)
}

func TestSelectPopupFromLeapMuxsWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	eventually(t, "the world", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.worlds[worldKey{p1.sessionID, 7}] != nil
	})
	eventually(t, "the mode push", func() bool { return f.server.called("Runtime.evaluate") >= 1 })

	// A call from another context is not LeapMux's world: it opens nothing.
	f.server.emit(p1.sessionID, "Runtime.bindingCalled", map[string]any{"name": "somethingElse", "payload": "{}", "executionContextId": 7})
	emitSelectReport(f, p1, 7, "select-1")
	state := waitStateOf(t, s, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil })
	popup := state.GetSelectPopup()
	assert.Equal(t, "world-7/select-1", popup.GetPopupId())
	assert.InDelta(t, 120, popup.GetAnchor().GetWidth(), 0)
	require.Len(t, popup.GetOptions(), 2)
	assert.Equal(t, int32(0), popup.GetOptions()[0].GetIndex())
	assert.Equal(t, int32(1), popup.GetOptions()[1].GetIndex())
	assert.Equal(t, "Cool", popup.GetOptions()[1].GetGroup())

	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "subtype": "node", "objectId": "select-object"}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"selected": []any{"b"}}}}, nil
	})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: popup.GetPopupId(), Indices: []int32{1}}}}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, f.server.called("Runtime.callFunctionOn"), "the answer runs the select action's path")
	assert.Nil(t, s.State().GetSelectPopup(), "an answer closes the popup")
	_, err = s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: popup.GetPopupId(), Indices: []int32{1}}}}, ActionOptions{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound, "a popup answers once")

	// A navigation closes an open popup.
	emitSelectReport(f, p1, 7, "select-2")
	waitStateOf(t, s, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil })
	_, err = s.Act(t.Context(), Actor{User: true}, navigate("https://example.com/next"), ActionOptions{})
	require.NoError(t, err)
	assert.Nil(t, s.State().GetSelectPopup())

	// The agents' control closes it, and the world stops intercepting.
	emitSelectReport(f, p1, 7, "select-3")
	waitStateOf(t, s, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil })
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	assert.Nil(t, s.State().GetSelectPopup())
	emitSelectReport(f, p1, 7, "select-4")
	// The page handles its events in order: once a later console line is
	// in, the report before it was handled.
	f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", map[string]any{"type": "log", "args": []any{map[string]any{"type": "string", "value": "after the report"}}, "executionContextId": 1, "timestamp": 1})
	eventually(t, "the marker", func() bool {
		res, _, err := s.Console(t.Context(), "", "probe", &leapmuxv1.BrowserConsoleQuery{IncludeRead: true})
		return err == nil && len(res.GetEntries()) > 0
	})
	assert.Nil(t, s.State().GetSelectPopup(), "a report while the agents control opens nothing")
}

func waitStateOf(t *testing.T, s *Session, ok func(*leapmuxv1.BrowserState) bool) *leapmuxv1.BrowserState {
	t.Helper()
	var state *leapmuxv1.BrowserState
	eventually(t, "the state", func() bool {
		state = s.State()
		return ok(state)
	})
	return state
}

// worldIDsOf lists the context ids of a page's LeapMux worlds on one CDP
// session, sorted.
func worldIDsOf(s *Session, p *Page, sessionID string) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var ids []int
	for key := range p.worlds {
		if key.sessionID == sessionID {
			ids = append(ids, int(key.contextID))
		}
	}
	slices.Sort(ids)
	return ids
}

// A world lives as long as its document: the page records LeapMux's worlds
// only, forgets one whose context the browser destroyed, and forgets every
// world of a session whose contexts the browser cleared.
func TestIsolatedWorldsFollowTheirDocuments(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-worlds", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "the frame", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })

	emitWorld(f, p1, 7, "world-7")
	emitWorld(f, p1, 8, "world-8")
	f.server.emit(p1.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 9, "origin": "https://example.com", "name": "", "uniqueId": "world-9",
		"auxData": map[string]any{"isDefault": true, "type": "default", "frameId": "frame-1"},
	}})
	f.server.emit("frame-child", "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 7, "origin": "https://child.test", "name": isolatedWorldName, "uniqueId": "child-world-7",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "child-frame"},
	}})
	eventually(t, "the frame's world", func() bool { return slices.Equal([]int{7}, worldIDsOf(s, p1, "frame-child")) })
	flushPageEvents(t, f, p1)
	assert.Equal(t, []int{7, 8}, worldIDsOf(s, p1, p1.sessionID), "the page's own world is no world of LeapMux")

	f.server.emit(p1.sessionID, "Runtime.executionContextDestroyed", map[string]any{"executionContextId": 7, "executionContextUniqueId": "world-7"})
	flushPageEvents(t, f, p1)
	assert.Equal(t, []int{8}, worldIDsOf(s, p1, p1.sessionID))
	assert.Equal(t, []int{7}, worldIDsOf(s, p1, "frame-child"), "a context id of another session is another context")

	f.server.emit(p1.sessionID, "Runtime.executionContextsCleared", map[string]any{})
	flushPageEvents(t, f, p1)
	assert.Empty(t, worldIDsOf(s, p1, p1.sessionID))
	assert.Equal(t, []int{7}, worldIDsOf(s, p1, "frame-child"), "a clear of one session keeps the worlds of another")
}

// modePushes lists, for each world's context id, the controller modes that
// the session sent it, in their order of arrival.
func modePushes(f *fakeCDPServer) map[int][]bool {
	out := map[int][]bool{}
	for _, c := range f.callLog("Runtime.evaluate") {
		var p struct {
			Expression string `json:"expression"`
			ContextID  int    `json:"contextId"`
		}
		_ = json.Unmarshal(c.params, &p)
		value, ok := strings.CutPrefix(p.Expression, "globalThis.__leapmuxUserControls = ")
		if !ok {
			continue
		}
		out[p.ContextID] = append(out[p.ContextID], value == "true")
	}
	return out
}

// A world learns who controls the tab when it is created, and again at each
// change of the controller.
func TestIsolatedWorldTakesTheControllerOfTheTab(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-modes", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, s.State().GetController(), "a tab with no agent starts under the user")
	waitModes := func(what string, want map[int][]bool) {
		t.Helper()
		eventually(t, what, func() bool {
			got := modePushes(f.server)
			for id, modes := range want {
				if !slices.Equal(modes, got[id]) {
					return false
				}
			}
			return len(got) == len(want)
		})
	}

	emitWorld(f, p1, 7, "world-7")
	waitModes("the mode of a world created under the user", map[int][]bool{7: {true}})
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	waitModes("the hand-over to the agents", map[int][]bool{7: {true, false}})
	emitWorld(f, p1, 8, "world-8")
	waitModes("the mode of a world created under the agents", map[int][]bool{7: {true, false}, 8: {false}})
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	waitModes("the user's control", map[int][]bool{7: {true, false, true}, 8: {false, true}})
	assert.Equal(t, map[int][]bool{7: {true, false, true}, 8: {false, true}}, modePushes(f.server), "a change to the same controller sends nothing")
}

// hookIsolatedEvals answers Runtime.evaluate outside the mode pushes with
// answer, and records the context of each such call.
func hookIsolatedEvals(f *sessionFixture, answer func(contextID int) (any, error)) (contexts func() []int) {
	var mu sync.Mutex
	var seen []int
	f.server.hook("Runtime.evaluate", func(params json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
			ContextID  int    `json:"contextId"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if strings.HasPrefix(p.Expression, "globalThis.__leapmuxUserControls") {
			return nil, nil
		}
		mu.Lock()
		seen = append(seen, p.ContextID)
		mu.Unlock()
		return answer(p.ContextID)
	})
	return func() []int {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

// A navigation can destroy the world that the page recorded before its event
// arrives: the evaluation looks the world up again once, and then fails.
func TestIsolatedEvalLooksUpAWorldThatANavigationDestroyedOnce(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-retry", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	eventually(t, "the world", func() bool { return slices.Equal([]int{7}, worldIDsOf(s, p1, p1.sessionID)) })
	f.server.hook("Page.createIsolatedWorld", func(json.RawMessage) (any, error) {
		return map[string]any{"executionContextId": 70}, nil
	})
	var mu sync.Mutex
	gone := map[int]bool{7: true}
	contexts := hookIsolatedEvals(f, func(contextID int) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if gone[contextID] {
			return nil, errors.New("Cannot find context with specified id")
		}
		return map[string]any{"result": map[string]any{"type": "number", "value": 2}}, nil
	})

	var out int
	require.NoError(t, p1.isolatedEval(t.Context(), "1 + 1", &out))
	assert.Equal(t, 2, out)
	assert.Equal(t, []int{7, 70}, contexts(), "the second try runs in a new world")
	assert.Empty(t, worldIDsOf(s, p1, p1.sessionID), "the destroyed world is forgotten")
	assert.Equal(t, 1, f.server.called("Page.createIsolatedWorld"))

	mu.Lock()
	gone[70] = true
	mu.Unlock()
	err := p1.isolatedEval(t.Context(), "1 + 1", &out)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Cannot find context with specified id")
	assert.Equal(t, []int{7, 70, 70, 70}, contexts(), "the lookup runs once more, not again and again")
}

func TestIsolatedEvalReportsTheErrorsOfTheEvaluation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-errors", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	eventually(t, "the world", func() bool { return slices.Equal([]int{7}, worldIDsOf(s, p1, p1.sessionID)) })
	var mu sync.Mutex
	var answer any
	var answerErr error
	contexts := hookIsolatedEvals(f, func(int) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return answer, answerErr
	})
	set := func(a any, err error) {
		mu.Lock()
		answer, answerErr = a, err
		mu.Unlock()
	}

	set(nil, errors.New("Internal error"))
	require.ErrorContains(t, p1.isolatedEval(t.Context(), "x", nil), "Internal error")
	assert.Equal(t, []int{7}, contexts(), "an error that is not about the context is not tried again")
	assert.Equal(t, []int{7}, worldIDsOf(s, p1, p1.sessionID), "the world stays")

	set(map[string]any{
		"result": map[string]any{"type": "object"},
		"exceptionDetails": map[string]any{"exceptionId": 1, "text": "Uncaught", "lineNumber": 0, "columnNumber": 0,
			"exception": map[string]any{"type": "object", "description": "ReferenceError: nope is not defined"}},
	}, nil)
	var actionErr *ActionError
	require.ErrorAs(t, p1.isolatedEval(t.Context(), "nope", nil), &actionErr)
	assert.Equal(t, "ReferenceError: nope is not defined", actionErr.Message)

	set(map[string]any{"result": map[string]any{"type": "undefined"}}, nil)
	out := "unchanged"
	require.NoError(t, p1.isolatedEval(t.Context(), "void 0", &out))
	assert.Equal(t, "unchanged", out, "a result with no value decodes nothing")
	set(map[string]any{"result": map[string]any{"type": "string", "value": "ignored"}}, nil)
	require.NoError(t, p1.isolatedEval(t.Context(), "'ignored'", nil), "a caller that wants no value gets none")
}

// The world of the main frame serves an evaluation; a world of another frame
// of the same session does not, and a page that recorded no main frame reads
// it from the frame tree.
func TestIsolatedContextIsTheMainFramesWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var mu sync.Mutex
	var tree any = map[string]any{"frameTree": map[string]any{}}
	var treeErr, createErr error
	f.server.hook("Page.getFrameTree", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return tree, treeErr
	})
	var created []string
	f.server.hook("Page.createIsolatedWorld", func(params json.RawMessage) (any, error) {
		var p struct {
			FrameID string `json:"frameId"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		defer mu.Unlock()
		if createErr != nil {
			return nil, createErr
		}
		created = append(created, p.FrameID)
		return map[string]any{"executionContextId": 70 + len(created)}, nil
	})
	set := func(frameID string, readErr, worldErr error) {
		mu.Lock()
		defer mu.Unlock()
		tree = map[string]any{"frameTree": map[string]any{"frame": map[string]any{
			"id": frameID, "loaderId": "loader-" + frameID, "url": "https://example.com/", "securityOrigin": "https://example.com", "mimeType": "text/html",
		}}}
		treeErr, createErr = readErr, worldErr
	}
	createdFrames := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(created)
	}
	s := f.session("tab-world-context", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	// The page started with a frame tree that held no frame.
	set("late-main", nil, nil)
	id, err := p1.isolatedContext(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 71, int(id))
	assert.Equal(t, []string{"late-main"}, createdFrames(), "the world goes in the main frame of the tree")

	set("late-main", errors.New("Target closed"), nil)
	_, err = p1.isolatedContext(t.Context())
	require.ErrorContains(t, err, "read the page's main frame")
	set("late-main", nil, errors.New("No frame for given id found"))
	_, err = p1.isolatedContext(t.Context())
	require.ErrorContains(t, err, "create LeapMux's world in the page")

	// A world of another frame does not serve the main frame.
	set("main", nil, nil)
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "main", "loaderId": "loader-main", "url": "https://example.com/", "securityOrigin": "https://example.com", "mimeType": "text/html",
	}})
	eventually(t, "the main frame", func() bool { return p1.mainFrame() == "main" })
	f.server.emit(p1.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 5, "origin": "https://ads.test", "name": isolatedWorldName, "uniqueId": "sub-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "sub-frame"},
	}})
	eventually(t, "the sub-frame's world", func() bool { return slices.Equal([]int{5}, worldIDsOf(s, p1, p1.sessionID)) })
	id, err = p1.isolatedContext(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 72, int(id))
	assert.Equal(t, []string{"late-main", "main"}, createdFrames())

	f.server.emit(p1.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 6, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": "main-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "main"},
	}})
	eventually(t, "the main frame's world", func() bool { return slices.Equal([]int{5, 6}, worldIDsOf(s, p1, p1.sessionID)) })
	id, err = p1.isolatedContext(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 6, int(id), "the main frame's world serves")
	assert.Len(t, createdFrames(), 2, "no new world")
}

// A <select> of an out-of-process iframe reports its box in the iframe's own
// viewport: the popup's anchor adds the offset of the iframe in the page.
func TestSelectPopupOfAnOutOfProcessIframeIsPlacedInThePage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-frame", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "the frame", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 42}, nil
	})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		quad := []any{100, 50, 400, 50, 400, 250, 100, 250}
		return map[string]any{"model": map[string]any{"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 300, "height": 200}}, nil
	})
	f.server.emit("frame-child", "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 5, "origin": "https://pay.test", "name": isolatedWorldName, "uniqueId": "frame-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "pay-frame"},
	}})
	eventually(t, "the frame's world", func() bool { return slices.Equal([]int{5}, worldIDsOf(s, p1, "frame-child")) })
	payload, err := json.Marshal(map[string]any{
		"popupId": "select-1", "multiple": false,
		"anchor":  map[string]any{"x": 10, "y": 20, "width": 120, "height": 24},
		"options": []any{map[string]any{"value": "visa", "label": "Visa", "selected": true, "disabled": false, "group": ""}},
	})
	require.NoError(t, err)
	f.server.emit("frame-child", "Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": string(payload), "executionContextId": 5})

	popup := waitStateOf(t, s, func(st *leapmuxv1.BrowserState) bool { return st.GetSelectPopup() != nil }).GetSelectPopup()
	assert.Equal(t, &leapmuxv1.BrowserRect{X: 110, Y: 70, Width: 120, Height: 24}, popup.GetAnchor())
	owners := f.server.callLog("DOM.getFrameOwner")
	require.Len(t, owners, 1)
	assert.Equal(t, p1.sessionID, owners[0].sessionID, "the page's session places its iframe")
	assert.JSONEq(t, `{"frameId":"pay-frame"}`, string(owners[0].params))

	p1.frameNavigated("other-child", &cdp.Frame{ID: "other-frame", ParentID: "main", LoaderID: "other-loader"}, false)
	assert.Equal(t, popup.GetPopupId(), s.State().GetSelectPopup().GetPopupId(), "an unrelated frame leaves the popup open")
	p1.frameNavigated("frame-child", &cdp.Frame{ID: "pay-frame", ParentID: "main", LoaderID: "next-loader"}, false)
	assert.Nil(t, s.State().GetSelectPopup(), "the owning frame's navigation closes the popup")
}

func TestSelectPopupDiscardsAnIframeReportWhenControlChangesDuringGeometry(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-control", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	f.server.emit(p.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "the frame", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })
	f.server.emit("frame-child", "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
		"id": 5, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": "frame-world",
		"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "pay-frame"},
	}})
	eventually(t, "the frame's world", func() bool { return slices.Equal([]int{5}, worldIDsOf(s, p, "frame-child")) })
	f.server.hook("DOM.getFrameOwner", func(json.RawMessage) (any, error) {
		return map[string]any{"backendNodeId": 42}, nil
	})
	started, proceed := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(proceed) })
	defer release()
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		close(started)
		<-proceed
		quad := []int{100, 50, 400, 50, 400, 250, 100, 250}
		return map[string]any{"model": map[string]any{
			"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 300, "height": 200,
		}}, nil
	})
	ctx := testutil.DeadlineContext(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		p.onBindingCalled("frame-child", runtime.EventBindingCalled{
			Name: selectBinding, ExecutionContextID: 5, Payload: `{"popupId":"select-1","anchor":{"x":10,"y":20,"width":120,"height":24}}`,
		})
	}()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("the report did not reach the frame geometry call")
	}
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	release()
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("the report did not finish")
	}
	assert.Nil(t, s.State().GetSelectPopup(), "a report from the previous period of user control is stale")
	// Verify the same geometry mock succeeds when control does not change.
	started = make(chan struct{})
	f.server.hook("DOM.getBoxModel", func(json.RawMessage) (any, error) {
		quad := []int{100, 50, 400, 50, 400, 250, 100, 250}
		return map[string]any{"model": map[string]any{
			"content": quad, "padding": quad, "border": quad, "margin": quad, "width": 300, "height": 200,
		}}, nil
	})
	p.onBindingCalled("frame-child", runtime.EventBindingCalled{
		Name: selectBinding, ExecutionContextID: 5, Payload: `{"popupId":"select-2","anchor":{"x":10,"y":20,"width":120,"height":24}}`,
	})
	require.NotNil(t, s.State().GetSelectPopup(), "a valid report opens the select popup when control does not change")
}

func TestIsolatedWorldModeRetriesAfterDialogCloses(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-dialog", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	eventually(t, "initial mode push", func() bool {
		return slices.Equal([]bool{true}, modePushes(f.server)[7])
	})

	f.server.emit(p1.sessionID, "Page.javascriptDialogOpening", map[string]any{"type": "alert", "message": "wait"})
	eventually(t, "dialog open", func() bool { return p1.Dialog() != nil })

	// Controller changes while dialog blocks Runtime.evaluate.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	// Close the dialog; the page must push the current controller mode.
	f.server.emit(p1.sessionID, "Page.javascriptDialogClosed", map[string]any{"result": true})
	eventually(t, "mode push after dialog closes", func() bool {
		pushes := modePushes(f.server)[7]
		return len(pushes) >= 2 && !pushes[len(pushes)-1]
	})
}

func TestIsolatedWorldModeUpdatesOpeningPopupPage(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-opening-popup", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")

	// Simulate an attached popup still preparing in s.pages with an isolated world.
	popup := newPage(s, p1.proc, 2, "popup-target", "popup-session")
	popup.preparing = true
	t.Cleanup(popup.stop)
	w := &world{key: worldKey{sessionID: popup.sessionID, contextID: 77}, uniqueID: "popup-world-77", frameID: "popup-frame"}
	s.mu.Lock()
	popup.worlds[w.key] = w
	s.pages[popup.id] = popup
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		delete(s.pages, popup.id)
		s.mu.Unlock()
	})

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	eventually(t, "mode push to opening popup world", func() bool {
		pushes := modePushes(f.server)[77]
		return len(pushes) >= 1 && !pushes[len(pushes)-1]
	})
}

func TestSelectPopupIgnoresAMalformedReport(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-malformed", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	emitWorld(f, p1, 7, "world-7")
	for _, payload := range []string{"not json", `{"popupId":""}`, `{"options":[{"value":"a"}]}`} {
		f.server.emit(p1.sessionID, "Runtime.bindingCalled", map[string]any{"name": selectBinding, "payload": payload, "executionContextId": 7})
	}
	flushPageEvents(t, f, p1)
	assert.Nil(t, s.State().GetSelectPopup(), "a report with no popup id opens nothing")
}

func TestSelectPopupRefusesAnAnswerFromAnotherWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-stale-popup-answer", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	emitWorld(f, p, 7, "old-world")
	emitSelectReport(f, p, 7, "select-1")
	first := waitStateOf(t, s, func(state *leapmuxv1.BrowserState) bool {
		return state.GetSelectPopup() != nil
	}).GetSelectPopup()
	p.worldDestroyed(p.sessionID, "old-world")
	require.Nil(t, s.State().GetSelectPopup())

	emitWorld(f, p, 8, "new-world")
	emitSelectReport(f, p, 8, "select-1")
	second := waitStateOf(t, s, func(state *leapmuxv1.BrowserState) bool {
		return state.GetSelectPopup() != nil
	}).GetSelectPopup()
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{
		SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{PopupId: first.GetPopupId()},
	}}, ActionOptions{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
	require.NotEqual(t, first.GetPopupId(), second.GetPopupId())
	assert.Equal(t, second.GetPopupId(), s.State().GetSelectPopup().GetPopupId())
}

func TestSelectPopupCanBeAnsweredAfterAnInvalidChoice(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-popup-retry", "")
	f.open(s)
	p := pageOf(t, s, "p1")
	emitWorld(f, p, 7, "world-7")
	emitSelectReport(f, p, 7, "select-1")
	pop := waitStateOf(t, s, func(state *leapmuxv1.BrowserState) bool {
		return state.GetSelectPopup() != nil
	}).GetSelectPopup()

	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "objectId": "select-object"}}, nil
	})
	var tries atomic.Int32
	f.server.hook("Runtime.callFunctionOn", func(json.RawMessage) (any, error) {
		out := map[string]any{}
		if tries.Add(1) == 1 {
			out["error"] = "no-match"
			out["missing"] = []string{"old"}
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": out}}, nil
	})
	answer := func(idx int32) error {
		_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_SelectPopup{SelectPopup: &leapmuxv1.BrowserSelectPopupAnswer{
				PopupId: pop.GetPopupId(), Indices: []int32{idx},
			}},
		}, ActionOptions{})
		return err
	}
	require.ErrorContains(t, answer(99), "no option matches")
	assert.Equal(t, pop.GetPopupId(), s.State().GetSelectPopup().GetPopupId())
	require.NoError(t, answer(1))
	assert.Nil(t, s.State().GetSelectPopup())
	assert.Equal(t, 2, f.server.called("Runtime.releaseObject"))
}

func TestWorldContextSelectsHighestIDAndReusesExistingForEffectiveOrigin(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-world-deterministic", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Page.frameNavigated", map[string]any{"frame": map[string]any{
		"id": "main", "loaderId": "loader-1", "url": "https://example.com/", "securityOrigin": "https://example.com", "mimeType": "text/html",
	}})
	eventually(t, "main frame recorded", func() bool { return p1.mainFrame() == "main" })
	for _, ctxID := range []int{5, 12, 9} {
		f.server.emit(p1.sessionID, "Runtime.executionContextCreated", map[string]any{"context": map[string]any{
			"id": ctxID, "origin": "https://example.com", "name": isolatedWorldName, "uniqueId": fmt.Sprintf("w-%d", ctxID),
			"auxData": map[string]any{"isDefault": false, "type": "isolated", "frameId": "main"},
		}})
	}
	eventually(t, "three worlds registered", func() bool {
		return slices.Equal([]int{5, 9, 12}, worldIDsOf(s, p1, p1.sessionID))
	})

	for range 50 {
		id, err := p1.isolatedContext(t.Context())
		require.NoError(t, err)
		assert.Equal(t, runtime.ExecutionContextID(12), id, "must deterministically select the highest execution context ID")
	}

	var evalContextID int
	f.server.hook("Runtime.evaluate", func(raw json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
			ContextID  int    `json:"contextId"`
		}
		_ = json.Unmarshal(raw, &p)
		if p.Expression == "globalThis.origin" {
			evalContextID = p.ContextID
			return map[string]any{"result": map[string]any{"type": "string", "value": "https://app.example"}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "undefined"}}, nil
	})
	origin, host := p1.readEffectiveFrameOrigin(t.Context(), NodeRef{SessionID: p1.sessionID, FrameID: "main"})
	assert.Equal(t, "https://app.example", origin)
	assert.Equal(t, "app.example", host)
	assert.Equal(t, 12, evalContextID, "readEffectiveFrameOrigin must reuse the existing LeapMux world")
	assert.Zero(t, f.server.called("Page.createIsolatedWorld"), "readEffectiveFrameOrigin must not create duplicate isolated worlds")
}
