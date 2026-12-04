package browser_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// moreActionsPage holds the controls of the actions that the fake browser
// cannot prove Chromium accepts: a button that logs each click, a scrollable
// box, a slider that follows plain mouse events, a multiple and a single
// <select>, a text field, a read-only field, and editable content.
const moreActionsPage = `<title>More actions</title>
<style>
body { margin: 0; }
#scroller { width: 200px; height: 100px; overflow: auto; }
#slider { position: absolute; left: 300px; top: 20px; width: 200px; height: 30px; background: #ccc; }
</style>
<button id="clicks" onclick="log('click ' + event.detail)" ondblclick="log('dblclick')" oncontextmenu="event.preventDefault(); log('contextmenu ' + event.button)">Clicks</button>
<div id="scroller"><div style="height: 1000px">tall</div></div>
<div id="slider"></div>
<select id="many" multiple aria-label="Many"><option value="a">A</option><option value="b">B</option><option value="c">C</option></select>
<select id="one" aria-label="One"><option>X</option><option>Y</option></select>
<input id="field" aria-label="Field" value="old text">
<input id="locked" aria-label="Locked" readonly value="fixed">
<div id="editor" contenteditable="true">draft</div>
<script>
window.events = [];
function log(s) { window.events.push(s); }
const slider = document.getElementById('slider');
let down = false;
slider.addEventListener('mousedown', (e) => { down = true; log('down ' + Math.round(e.offsetX)); });
document.addEventListener('mousemove', () => { if (down) log('move'); });
document.addEventListener('mouseup', (e) => { if (down) { down = false; log('up ' + Math.round(e.clientX)); } });
</script>`

func selectorOf(selector string) *leapmuxv1.BrowserLocator {
	return &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Selector{Selector: selector}}
}

// TestActionsThatOnlyARealBrowserProves runs the actions whose CDP events
// only Chromium can judge: the click count and the button of a click, a
// wheel at an element, a drag that no HTML drag starts, the options of a
// multiple <select>, the macOS editing command of Mod+A, and text into
// editable content.
func TestActionsThatOnlyARealBrowserProves(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": moreActionsPage, "/other": `<title>Other</title><p>Another page</p>`})
	s := h.open("tab-more-actions", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), 3*integrationTimeout)
	defer cancel()
	a := &actionHarness{t: t, s: s, ctx: ctx}
	waitState(t, s, "the page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "More actions"
	})
	evalString := func(expression string) string {
		t.Helper()
		var value string
		require.NoError(t, json.Unmarshal([]byte(evalJSONOn(t, ctx, s, expression)), &value))
		return value
	}

	t.Run("a double click counts each press and a right click opens the context menu", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: selectorOf("#clicks"), ClickCount: 2}}})
		require.NoError(t, err)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{Locator: selectorOf("#clicks"), Button: leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"click 1", "click 2", "dblclick", "contextmenu 2"}, a.events())
	})
	t.Run("a scroll at an element scrolls that element", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Scroll{Scroll: &leapmuxv1.BrowserScrollAction{Locator: selectorOf("#scroller"), DeltaY: 300}}})
		require.NoError(t, err)
		eventually(t, "the box to scroll", func() bool {
			return evalJSONOn(t, ctx, s, "document.getElementById('scroller').scrollTop > 0") == "true"
		})
		assert.Equal(t, "0", evalJSONOn(t, ctx, s, "window.scrollY"), "the page itself stays")
	})
	t.Run("a drag that starts no HTML drag moves the mouse in steps", func(t *testing.T) {
		before := len(a.events())
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Drag{Drag: &leapmuxv1.BrowserDragAction{
			From: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 310, Y: 35}}},
			To:   &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Point{Point: &leapmuxv1.BrowserPoint{X: 450, Y: 35}}},
		}}})
		require.NoError(t, err)
		assert.Equal(t, []string{"down 10", "move", "move", "move", "move", "move", "up 450"}, a.events()[before:])
	})
	t.Run("select sets every value of a multiple select and refuses two for a single one", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: selectorOf("#many"), Values: []string{"a", "C"}}}})
		require.NoError(t, err)
		assert.JSONEq(t, `["a","c"]`, evalJSONOn(t, ctx, s, "Array.from(document.getElementById('many').selectedOptions).map((o) => o.value)"), "a value or a label selects an option")
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Select{Select: &leapmuxv1.BrowserSelectAction{Locator: selectorOf("#one"), Values: []string{"X", "Y"}}}})
		requireActionError(t, err, "the <select> takes one option, and the values match more than one")
		assert.Equal(t, "X", evalString("document.getElementById('one').value"), "a refused select changes nothing")
	})
	t.Run("Mod+A selects the whole field on every platform", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Press{Press: &leapmuxv1.BrowserPressAction{Locator: selectorOf("#field"), Keys: "Mod+A"}}})
		require.NoError(t, err)
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Type{Type: &leapmuxv1.BrowserTypeAction{Text: "new", DelayMs: 20}}})
		require.NoError(t, err)
		assert.Equal(t, "new", evalString("document.getElementById('field').value"), "the typed text replaced the selection")
	})
	t.Run("fill refuses a read-only field and replaces editable content", func(t *testing.T) {
		_, err := a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: selectorOf("#locked"), Text: "x"}}})
		requireActionError(t, err, "the element is read-only")
		assert.Equal(t, "fixed", evalString("document.getElementById('locked').value"))
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_Fill{Fill: &leapmuxv1.BrowserFillAction{Locator: selectorOf("#editor"), Text: "final"}}})
		require.NoError(t, err)
		assert.Equal(t, "final", evalString("document.getElementById('editor').innerText"))
	})
	t.Run("forward goes back to the page that back left", func(t *testing.T) {
		history := func(step leapmuxv1.BrowserHistoryStep) (*leapmuxv1.ActOnBrowserResponse, error) {
			return a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_History{History: step}})
		}
		_, err := history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD)
		requireActionError(t, err, "the page has no later page to go forward to")
		_, err = a.act(&leapmuxv1.ActOnBrowserRequest{Action: &leapmuxv1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: srv.URL + "/other"}})
		require.NoError(t, err)
		resp, err := history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK)
		require.NoError(t, err)
		assert.Equal(t, srv.URL+"/", resp.GetTarget().GetUrl())
		assert.True(t, resp.GetEffects().GetNavigated())
		resp, err = history(leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD)
		require.NoError(t, err)
		assert.Equal(t, srv.URL+"/other", resp.GetTarget().GetUrl())
		assert.True(t, resp.GetEffects().GetNavigated())
	})
}
