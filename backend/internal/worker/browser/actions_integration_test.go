package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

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
		integrationEventually(t, "the box to scroll", func() bool {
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

func TestWaitForSelectorFindsALaterVisibleMatch(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Ready</title><p hidden class="ready">Hidden</p><p class="ready">Visible</p>`})
	s := h.open("tab-visible-selector", srv.URL+"/")
	waitState(t, s, "the page", func(state *leapmuxv1.BrowserState) bool {
		return activePage(state).GetTitle() == "Ready"
	})
	response, err := s.Wait(t.Context(), &leapmuxv1.WaitForBrowserRequest{
		// A busy host needs seconds for the first answer of Chromium.
		TimeoutMs: int32(integrationTimeout.Milliseconds()),
		Condition: &leapmuxv1.WaitForBrowserRequest_Selector{Selector: ".ready"},
	})
	require.NoError(t, err)
	assert.True(t, response.GetMet())
}

func TestSelectRefusesDisabledControlsAndOptions(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>Disabled controls</title>
<fieldset disabled><select id="fieldset"><option value="a">A</option><option value="b">B</option></select></fieldset>
<select id="group"><option value="a">A</option><optgroup disabled><option value="b">B</option></optgroup></select>
<select id="option"><option value="a">A</option><option disabled value="b">B</option></select>`})
	s := h.open("tab-disabled-select", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	waitState(t, s, "the page", func(state *leapmuxv1.BrowserState) bool {
		return activePage(state).GetTitle() == "Disabled controls"
	})
	for _, selector := range []string{"#fieldset", "#group", "#option"} {
		_, err := s.Act(ctx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
			Action: &leapmuxv1.ActOnBrowserRequest_Select{
				Select: &leapmuxv1.BrowserSelectAction{Locator: selectorOf(selector), Values: []string{"b"}},
			},
		}, ActionOptions{})
		require.ErrorContains(t, err, "disabled", selector)
	}
	assert.JSONEq(t, `["a","a","a"]`, evalJSONOn(t, ctx, s, "Array.from(document.querySelectorAll('select'), s => s.value)"))
}

func TestBackThroughAFragmentReturnsWithTheUpdatedURL(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<!doctype html><title>History</title><p id="top">History</p>`})
	s := h.open("tab-fragment-back", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	evalJSONOn(t, ctx, s, "(location.hash = 'top')")
	waitState(t, s, "the fragment", func(state *leapmuxv1.BrowserState) bool {
		return activePage(state).GetUrl() == srv.URL+"/#top"
	})
	// The same-document event must complete this action before the normal
	// cross-document load timer.
	backCtx, cancelBack := context.WithTimeout(ctx, 10*time.Second)
	defer cancelBack()
	response, err := s.Act(backCtx, Actor{User: true}, &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_History{History: leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK},
	}, ActionOptions{})
	require.NoError(t, err)
	assert.Equal(t, srv.URL+"/", response.GetTarget().GetUrl())
	assert.True(t, response.GetEffects().GetNavigated())
}

// Chromium sends a mouse event to the frame that its last composed frame shows
// at the point, which can be older than the page's layout after a scroll. Here
// each button comes to the place that the other frame had before the scroll, so
// a click with an old frame presses the other button. A page that just loaded
// has the oldest frames, so each round opens one.
func TestClickReachesTheFrameUnderThePointerAfterAScroll(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePagesOnPort(t, func(port string) map[string]string {
		parent := func(child string) string {
			return `<title>Two frames</title><style>body{margin:0;height:4000px}
iframe{position:absolute; left:500px; top:300px; width:300px; height:200px; border:0}
button{position:absolute; left:600px; top:2000px}</style>
<iframe title="Child" src="http://localhost:` + port + child + `"></iframe>
<button onclick="console.log('top clicked')">Top action</button>`
		}
		const child = `<title>Child</title><button style="position:absolute; left:110px; top:80px" onclick="console.log('child clicked')">Child action</button>`
		return map[string]string{
			"/standard": "<!doctype html>" + parent("/child"), "/child": "<!doctype html>" + child,
			"/quirks": parent("/quirks-child"), "/quirks-child": child,
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	for round := range 8 {
		// Without a doctype, a document is in quirks mode, where a bare :hover
		// matches links only.
		page := []string{"/standard", "/quirks"}[round%2]
		s := h.open(fmt.Sprintf("tab-frame-routing-%d", round), srv.URL+page)
		clicked := func() []string {
			var out []string
			for _, line := range consoleTexts(t, s, "") {
				if _, text, ok := strings.Cut(line, " "); ok && strings.HasSuffix(text, " clicked") {
					out = append(out, text)
				}
			}
			return out
		}
		integrationEventually(t, "the button of the iframe", func() bool {
			found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Child action", Role: "button"})
			return err == nil && len(found.GetElements()) == 1
		})
		var want []string
		for _, target := range []struct {
			locator *leapmuxv1.BrowserLocator
			text    string
		}{
			{selectorLocator("button"), "top clicked"},
			// The button of the iframe is in the center of the iframe element.
			{selectorLocator("iframe"), "child clicked"},
		} {
			_, err := s.Act(ctx, Actor{User: true}, clickRequestAt(target.locator), ActionOptions{})
			require.NoError(t, err)
			want = append(want, target.text)
			require.Eventually(t, func() bool { return len(clicked()) >= len(want) }, 5*time.Second, 20*time.Millisecond, "round %d: no button got the click for %q", round, target.text)
			require.Equal(t, want, clicked(), "round %d", round)
		}
		h.manager.CloseSession(s.key.UserID, s.key.TabID)
	}
}

func TestClickOnAnIframeRefUsesItsCurrentPositionAndParentHit(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePagesOnPort(t, func(port string) map[string]string {
		return map[string]string{
			"/": `<!doctype html><title>Frame host</title>
<div style="height:1200px"></div>
<iframe title="Child" style="transform-origin:top left; transform:scale(.5)" src="http://localhost:` + port + `/child"></iframe>
<div id="overlay" hidden style="position:fixed; inset:0; z-index:1">Overlay</div>`,
			"/child": `<!doctype html><title>Child</title><button style="position:absolute; left:110px; top:80px" onclick="console.log('child clicked')">Child action</button>`,
		}
	})
	s := h.open("tab-frame-pointer", srv.URL+"/")
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	var ref string
	integrationEventually(t, "the child button to appear in Find", func() bool {
		found, _, err := s.Find(ctx, "", &leapmuxv1.BrowserFindQuery{Text: "Child action", Role: "button"})
		if err != nil || len(found.GetElements()) != 1 {
			return false
		}
		ref = found.GetElements()[0].GetRef()
		return true
	})
	click := &leapmuxv1.ActOnBrowserRequest{
		Action: &leapmuxv1.ActOnBrowserRequest_Click{Click: &leapmuxv1.BrowserPointerAction{
			Locator: &leapmuxv1.BrowserLocator{Locator: &leapmuxv1.BrowserLocator_Ref{Ref: ref}},
		}},
	}
	user := Actor{User: true}
	_, err := s.Act(ctx, user, click, ActionOptions{})
	require.NoError(t, err)
	integrationEventually(t, "the child button to receive the click after scrolling", func() bool {
		return containsText(consoleTexts(t, s, ""), "child clicked")
	})
	evalJSONOn(t, ctx, s, "(document.getElementById('overlay').hidden = false)")
	_, err = s.Act(ctx, user, click, ActionOptions{})
	require.ErrorContains(t, err, "covered by an element in a parent frame")
}
