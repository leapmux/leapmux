package browser

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
)

// attachIframe attaches an out-of-process iframe to the page p1, on a CDP
// session of its own, and waits until the page knows it.
func attachIframe(t *testing.T, f *sessionFixture, s *Session, sessionID, frameID string) {
	t.Helper()
	p := pageOf(t, s, "p1")
	event := attachChildEvent(s, sessionID, "iframe", false)
	event["targetInfo"].(map[string]any)["targetId"] = frameID
	f.server.emit(p.sessionID, "Target.attachedToTarget", event)
	eventually(t, "the iframe", p.hasIframeSession)
}

// composedSessions lists the CDP sessions that waited for their frames, in turn.
func composedSessions(f *sessionFixture) []string {
	var out []string
	for _, c := range f.server.callLog("Runtime.evaluate") {
		if strings.Contains(string(c.params), "requestAnimationFrame") {
			out = append(out, c.sessionID)
		}
	}
	return out
}

func mouseEventTypes(t *testing.T, f *sessionFixture) []string {
	t.Helper()
	var out []string
	for _, e := range actionMouseEvents(t, f.server, 0) {
		out = append(out, e.Type)
	}
	return out
}

// The browser can send a pointer to another frame after a scroll. A click
// repeats the move until the node under the pointer has it, and presses then.
func TestClickRepeatsTheMoveUntilThePointerArrives(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-pointer-route", "")
	f.open(s)
	attachIframe(t, f, s, "ad-session", "frame-ad")
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}, functions: map[string][]any{hoveredFn: {false, false, true}}})

	outcome, timers := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, clickRequestAt(selectorLocator("#go")))
	require.NoError(t, outcome.err)
	assert.Equal(t, []string{"mouseMoved", "mouseMoved", "mouseMoved", "mousePressed", "mouseReleased"}, mouseEventTypes(t, f))
	assert.Contains(t, timers, actionTimer{"pointer-route", pointerRouteInterval})
	assert.Len(t, composedSessions(f), 3, "the page composes its layout before each move")
}

// A pointer that never arrives fails the click. A press would go to the frame
// that has the pointer instead.
func TestClickFailsWhenThePointerNeverArrives(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-pointer-lost", "")
	f.open(s)
	attachIframe(t, f, s, "ad-session", "frame-ad")
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}, functions: map[string][]any{hoveredFn: {false}}})

	outcome, _ := actAndDriveTimers(t, ctx, clock, s, Actor{User: true}, clickRequestAt(selectorLocator("#go")))
	requireActionErrorMessage(t, outcome.err, "the pointer does not reach this point of the page: the browser sends it to another frame")
	assert.NotContains(t, mouseEventTypes(t, f), "mousePressed")
	assert.Len(t, mouseEventTypes(t, f), int(pointerRouteTimeout/pointerRouteInterval)+1)
}

// A page without out-of-process iframes has one frame that can get the
// pointer, so its actions move once and ask nothing.
func TestClickOnAPageWithoutIframesMovesOnce(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pointer-plain", "")
	f.open(s)
	target := scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}, functions: map[string][]any{hoveredFn: {false}}})
	_, err := s.Act(t.Context(), Actor{User: true}, clickRequestAt(selectorLocator("#go")), ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, []string{"mouseMoved", "mousePressed", "mouseReleased"}, mouseEventTypes(t, f))
	assert.Empty(t, composedSessions(f))
	assert.Zero(t, target.calls[hoveredFn])
}

// Only a clear "no" repeats the move. A point or a node that cannot answer does
// not fail an action that the browser may well have done.
func TestPointerArrivedAcceptsANodeThatCannotAnswer(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		hitFails bool
		method   string
	}{
		"no node at the point":      {hitFails: true},
		"a node that went away":     {method: "DOM.resolveNode"},
		"a document that went away": {method: "Runtime.callFunctionOn"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s := f.session("tab-pointer-unknown", "")
			f.open(s)
			attachIframe(t, f, s, "ad-session", "frame-ad")
			scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}, hitFails: tc.hitFails})
			if tc.method != "" {
				f.server.hook(tc.method, func(json.RawMessage) (any, error) { return nil, errors.New("Could not find node with given id") })
			}
			require.NoError(t, pageOf(t, s, "p1").movePointer(testutil.DeadlineContext(t), point{120, 210}, 0))
			assert.Equal(t, []string{"mouseMoved"}, mouseEventTypes(t, f))
		})
	}
}

// A dialog is the result of the move, not a pointer that went elsewhere.
func TestMovePointerReportsADialogThatTheMoveOpened(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pointer-dialog", "")
	f.open(s)
	attachIframe(t, f, s, "ad-session", "frame-ad")
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}, functions: map[string][]any{hoveredFn: {false}}})
	p := pageOf(t, s, "p1")
	f.server.hook("Input.dispatchMouseEvent", func(json.RawMessage) (any, error) {
		p.setDialog(&leapmuxv1.BrowserDialog{Kind: leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT})
		return nil, nil
	})
	require.ErrorIs(t, p.movePointer(testutil.DeadlineContext(t), point{120, 210}, 0), errDialogOpen)
	assert.Equal(t, []string{"mouseMoved"}, mouseEventTypes(t, f))
}

// A wheel goes to the frame that the browser composed at its point, like a
// click, so the page composes its layout after the scroll into view.
func TestScrollComposesTheLayoutBeforeTheWheel(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-pointer-wheel", "")
	f.open(s)
	attachIframe(t, f, s, "ad-session", "frame-ad")
	scriptActionTarget(f, &actionTarget{quads: [][][]float64{{boxQuad(100, 200, 40, 20)}}})
	_, err := s.Act(t.Context(), Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{Locator: selectorLocator("#list"), DeltaY: 100}}}, ActionOptions{})
	require.NoError(t, err)
	var order []string
	for _, c := range f.server.callLog("DOM.scrollIntoViewIfNeeded", "Runtime.evaluate", "Input.dispatchMouseEvent") {
		if c.method != "Runtime.evaluate" || strings.Contains(string(c.params), "requestAnimationFrame") {
			order = append(order, c.method)
		}
	}
	assert.Equal(t, []string{"DOM.scrollIntoViewIfNeeded", "Runtime.evaluate", "Input.dispatchMouseEvent"}, order)
}
