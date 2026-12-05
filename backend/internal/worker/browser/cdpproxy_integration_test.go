package browser_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
)

// cdpProxyFormPage is a page whose button changes a line of text.
const cdpProxyFormPage = `<title>Form</title>
<button id="go" style="position:absolute;left:40px;top:40px;width:120px;height:40px" onclick="document.getElementById('out').textContent='clicked'">Go</button>
<p id="out" style="position:absolute;top:120px">idle</p>`

// evaluateOn evaluates an expression on a client's session and returns its
// value as JSON.
func evaluateOn(t *testing.T, client *browser.CDPTestClient, sessionID, expression string) json.RawMessage {
	t.Helper()
	answer := client.Call(sessionID, "Runtime.evaluate", map[string]any{"expression": expression, "returnByValue": true})
	require.Nil(t, answer.Error, "evaluate %s", expression)
	var result struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	require.NoError(t, json.Unmarshal(answer.Result, &result))
	return result.Result.Value
}

// TestCdpProxyServesPlaywrightsConnectSequence is Item 56's check against
// the real browser: a raw client replays what Playwright's connectOverCDP
// sends, clicks a button on the page that the user watches, and reaches
// nothing of a second session in the same browser.
func TestCdpProxyServesPlaywrightsConnectSequence(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": cdpProxyFormPage, "/other": `<title>Other</title><p>other</p>`})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-cdp", URL: srv.URL + "/", OwnerTabID: "agent-1"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	other := h.open("tab-other", srv.URL+"/other")
	otherContext := browser.ContextIDForTest(other)
	otherPage := browser.PageTargetIDForTest(other, "p1")
	require.NotEmpty(t, otherContext)
	require.NotEmpty(t, otherPage)
	waitState(t, s, "the form page", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Form"
	})

	s.SetRawCDP(true)
	agent := browser.Actor{AgentTabID: "agent-1"}
	endpoint, err := s.OpenCDPEndpoint(agent)
	require.NoError(t, err)
	client, _, err := browser.DialCDPForTest(t, endpoint.GetWsUrl())
	require.NoError(t, err)

	// The connect sequence of Playwright's connectOverCDP.
	version := client.Call("", "Browser.getVersion", nil)
	require.Nil(t, version.Error)
	assert.Contains(t, string(version.Result), "Chrome")
	info := client.Call("", "Target.getTargetInfo", nil)
	require.Nil(t, info.Error)
	assert.Contains(t, string(info.Result), `"type":"browser"`)
	id := client.Send("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true})
	answer, answerAt := client.Answer(id)
	require.Nil(t, answer.Error)
	download := client.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "allowAndName", "eventsEnabled": true})
	require.Nil(t, download.Error)

	attached, at := client.Events("Target.attachedToTarget")
	require.Len(t, attached, 1, "only the session's own page")
	assert.Less(t, at[0], answerAt, "the page's session comes before the answer")
	var event struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			TargetID string `json:"targetId"`
			URL      string `json:"url"`
		} `json:"targetInfo"`
	}
	require.NoError(t, json.Unmarshal(attached[0].Params, &event))
	assert.Equal(t, browser.PageTargetIDForTest(s, "p1"), event.TargetInfo.TargetID)
	assert.Equal(t, srv.URL+"/", event.TargetInfo.URL)
	page := event.SessionID

	// Click the button through the attached session.
	var box struct{ X, Y, Width, Height float64 }
	require.NoError(t, json.Unmarshal(evaluateOn(t, client, page, `(() => { const r = document.getElementById('go').getBoundingClientRect(); return {X: r.x, Y: r.y, Width: r.width, Height: r.height} })()`), &box))
	x, y := box.X+box.Width/2, box.Y+box.Height/2
	for _, kind := range []string{"mousePressed", "mouseReleased"} {
		click := client.Call(page, "Input.dispatchMouseEvent", map[string]any{"type": kind, "x": x, "y": y, "button": "left", "buttons": 1, "clickCount": 1})
		require.Nil(t, click.Error, kind)
	}
	assert.JSONEq(t, `"clicked"`, string(evaluateOn(t, client, page, `document.getElementById('out').textContent`)))
	// The page is the one that the user watches.
	snapshot, _, err := s.Snapshot(ctx, "", &leapmuxv1.BrowserSnapshotQuery{})
	require.NoError(t, err)
	assert.Contains(t, snapshot.GetText(), "clicked")

	// At the browser level: no new context, and no session that the proxy did
	// not attach, the other session's own page session included.
	require.NotNil(t, client.Call("", "Target.createBrowserContext", map[string]any{}).Error)
	for _, guessed := range []string{"0123456789ABCDEF0123456789ABCDEF", browser.PageSessionIDForTest(other, "p1"), browser.PageSessionIDForTest(s, "p1")} {
		refused := client.Call(guessed, "Runtime.evaluate", map[string]any{"expression": "document.title"})
		require.NotNil(t, refused.Error, guessed)
		assert.Equal(t, int64(-32001), refused.Error.Code, guessed)
	}
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"Target.attachToTarget", map[string]any{"targetId": otherPage, "flatten": true}},
		{"Target.closeTarget", map[string]any{"targetId": otherPage}},
		{"Target.getTargetInfo", map[string]any{"targetId": otherPage}},
	} {
		require.NotNil(t, client.Call("", call.method, call.params).Error, "browser level: %s", call.method)
	}
	targets := client.Call("", "Target.getTargets", nil)
	require.Nil(t, targets.Error)
	assert.NotContains(t, string(targets.Result), otherPage, "the list leaves out the other session's page")

	// On the attached page session, which Chromium would give browser-wide
	// access.
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"Target.getTargets", nil},
		{"Target.closeTarget", map[string]any{"targetId": otherPage}},
		{"Target.attachToTarget", map[string]any{"targetId": otherPage, "flatten": true}},
		{"Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": otherContext}},
		{"Target.sendMessageToTarget", map[string]any{"targetId": otherPage, "message": `{"id":1,"method":"Runtime.evaluate","params":{"expression":"1"}}`}},
		{"Browser.crash", nil},
		{"Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "browserContextId": otherContext}},
		// Chromium answers these on a page session of the pipe's client, and
		// PWA.getOsAppState crashed the whole browser (Probe results).
		{"PWA.getOsAppState", map[string]any{"manifestId": srv.URL + "/manifest.json"}},
		{"Extensions.getStorageItems", map[string]any{"id": "abcdefghijklmnopabcdefghijklmnop", "storageArea": "local"}},
		{"Tracing.getCategories", nil},
		{"Cast.disable", nil},
		{"Memory.getBrowserSamplingProfile", nil},
	} {
		refused := client.Call(page, call.method, call.params)
		require.NotNil(t, refused.Error, "page session: %s", call.method)
		assert.Contains(t, refused.Error.Message, "on a page session", call.method)
	}
	// The other session's page is unchanged, and the browser still runs.
	otherState := other.State()
	require.Len(t, otherState.GetPages(), 1)
	assert.Equal(t, srv.URL+"/other", otherState.GetPages()[0].GetUrl())
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY, otherState.GetStatus())
	assert.JSONEq(t, `2`, string(evaluateOn(t, client, page, `1+1`)))

	// The client detaches a second session of its own page, as Playwright
	// detaches a target that it does not follow: Chromium announces the
	// detach, and the session is the client's no more.
	second := client.Call("", "Target.attachToTarget", map[string]any{"targetId": browser.PageTargetIDForTest(s, "p1"), "flatten": true})
	require.Nil(t, second.Error)
	var secondSession struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(second.Result, &secondSession))
	require.Nil(t, client.Call("", "Target.detachFromTarget", map[string]any{"sessionId": secondSession.SessionID}).Error)
	client.WaitEvent("Target.detachedFromTarget", func(m browser.CDPTestMessage) bool {
		return m.SessionID == "" && strings.Contains(string(m.Params), secondSession.SessionID)
	})
	detached := client.Call(secondSession.SessionID, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, detached.Error, "a detached session is no longer the client's")
	assert.JSONEq(t, `2`, string(evaluateOn(t, client, page, `1+1`)), "the first session stays attached")

	// A page that the client opens is a page of the session, and its session
	// reaches the client before the answer, as Playwright's newPage expects.
	id = client.Send("", "Target.createTarget", map[string]any{"url": "about:blank"})
	created, createdAt := client.Answer(id)
	require.Nil(t, created.Error)
	var newTarget struct {
		TargetID string `json:"targetId"`
	}
	require.NoError(t, json.Unmarshal(created.Result, &newTarget))
	attached, at = client.Events("Target.attachedToTarget")
	require.Len(t, attached, 3, "the page's two sessions, then the new page's")
	assert.Contains(t, string(attached[2].Params), newTarget.TargetID)
	assert.Less(t, at[2], createdAt)
	require.Len(t, s.State().GetPages(), 2)
	require.Nil(t, client.Call("", "Target.closeTarget", map[string]any{"targetId": newTarget.TargetID}).Error)
	waitState(t, s, "the closed page to leave", func(st *leapmuxv1.BrowserState) bool { return len(st.GetPages()) == 1 })

	// Taking control disconnects the client.
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	closed := client.WaitClosed()
	var closeErr websocket.CloseError
	require.ErrorAs(t, closed, &closeErr)
	assert.Equal(t, websocket.StatusGoingAway, closeErr.Code)
	assert.Equal(t, "the user took control of the browser tab", closeErr.Reason)

	eventually(t, "the disconnect in the activity log", func() bool {
		res, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: 1000})
		if err != nil || len(res.GetEntries()) == 0 {
			return false
		}
		last := res.GetEntries()[len(res.GetEntries())-1]
		return last.GetVerb() == "raw CDP client disconnected"
	})
	res, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: 1000})
	require.NoError(t, err)
	var verbs []string
	for _, e := range res.GetEntries() {
		verbs = append(verbs, e.GetVerb())
		assert.Equal(t, "agent-1", e.GetAgentId(), "each entry names the agent that opened the endpoint")
	}
	assert.Equal(t, "raw CDP client connected", verbs[0])
	assert.Contains(t, verbs, "raw CDP Target.setAutoAttach")
	assert.Contains(t, verbs, "raw CDP Target.createTarget")
	assert.Contains(t, verbs, "raw CDP Target.sendMessageToTarget")
	_, err = s.OpenCDPEndpoint(agent)
	require.Error(t, err, "no endpoint opens while the user controls")
}

// TestCdpProxyDisallowingRawCDPDisconnectsTheClient: the user's Allow raw
// CDP off closes the endpoint of a real session and its client.
func TestCdpProxyDisallowingRawCDPDisconnectsTheClient(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-cdp-off", URL: browser.AboutBlank, OwnerTabID: "agent-1"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	s.SetRawCDP(true)
	endpoint, err := s.OpenCDPEndpoint(browser.Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	client, _, err := browser.DialCDPForTest(t, endpoint.GetWsUrl())
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)

	s.SetRawCDP(false)
	var closeErr websocket.CloseError
	require.ErrorAs(t, client.WaitClosed(), &closeErr)
	assert.Equal(t, "the user turned off raw CDP for the browser tab", closeErr.Reason)
	_, resp, err := browser.DialCDPForTest(t, endpoint.GetWsUrl())
	require.Error(t, err, "the endpoint closed")
	if resp != nil {
		// Another listener took the free port; it does not know the token.
		assert.NotEqual(t, 101, resp.StatusCode)
	}
	assert.False(t, s.State().GetRawCdpAllowed())
}

// TestCdpProxyDiscoveryNamesOnlyTheSessionsTargets: a discovering client of
// the real browser hears of its session's targets, a page that it opens among
// them, and nothing of a second session in the same browser, whose page
// navigates meanwhile.
func TestCdpProxyDiscoveryNamesOnlyTheSessionsTargets(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	srv := servePages(t, map[string]string{"/": `<title>Mine</title>`, "/other": `<title>Other</title>`, "/other-next": `<title>Other next</title>`})
	ctx, cancel := context.WithTimeout(t.Context(), integrationTimeout)
	defer cancel()
	s, err := h.manager.Session(ctx, browser.SessionKey{UserID: userid.MustNew("user-1"), TabID: "tab-discover", URL: srv.URL + "/", OwnerTabID: "agent-1"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureOpen(ctx))
	other := h.open("tab-discover-other", srv.URL+"/other")
	otherPage := browser.PageTargetIDForTest(other, "p1")
	mine := browser.PageTargetIDForTest(s, "p1")
	require.NotEmpty(t, otherPage)
	require.NotEmpty(t, mine)

	s.SetRawCDP(true)
	endpoint, err := s.OpenCDPEndpoint(browser.Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	client, _, err := browser.DialCDPForTest(t, endpoint.GetWsUrl())
	require.NoError(t, err)
	id := client.Send("", "Target.setDiscoverTargets", map[string]any{"discover": true})
	answer, answerAt := client.Answer(id)
	require.Nil(t, answer.Error)
	// Chromium's own targets of the context, such as the omnibox popup, can
	// come too; the session's page is among the targets named before the
	// answer.
	created, at := client.Events("Target.targetCreated")
	namedMine := false
	for i, ev := range created {
		if strings.Contains(string(ev.Params), mine) {
			namedMine = true
			assert.Less(t, at[i], answerAt, "named before the answer")
		}
	}
	assert.True(t, namedMine, "the session's page is named")

	// The other session's page navigates, and the client opens a page.
	require.NoError(t, other.Navigate(ctx, "", srv.URL+"/other-next"))
	waitState(t, other, "the other page's next title", func(st *leapmuxv1.BrowserState) bool {
		page := activePage(st)
		return page != nil && page.GetTitle() == "Other next"
	})
	opened := client.Call("", "Target.createTarget", map[string]any{"url": "about:blank"})
	require.Nil(t, opened.Error)
	var newTarget struct {
		TargetID string `json:"targetId"`
	}
	require.NoError(t, json.Unmarshal(opened.Result, &newTarget))
	client.WaitEvent("Target.targetCreated", func(m browser.CDPTestMessage) bool {
		return strings.Contains(string(m.Params), newTarget.TargetID)
	})

	// A forwarded call's answer follows every event that the browser sent
	// before it, so the client already holds whatever the proxy relayed.
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": mine, "flatten": true})
	require.Nil(t, attached.Error)
	var session struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &session))
	assert.JSONEq(t, `2`, string(evaluateOn(t, client, session.SessionID, `1+1`)))
	for _, method := range []string{"Target.targetCreated", "Target.targetInfoChanged", "Target.targetDestroyed"} {
		events, _ := client.Events(method)
		for _, ev := range events {
			assert.NotContains(t, string(ev.Params), otherPage, "%s names a target of another session", method)
			assert.NotContains(t, string(ev.Params), "Other", "%s shows a title of another session", method)
		}
	}
}
