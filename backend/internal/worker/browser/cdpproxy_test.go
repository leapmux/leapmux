package browser

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/util/testutil"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

// cdpTestWait limits one wait of a raw CDP test; nothing asserts it.
const cdpTestWait = 30 * time.Second

// CDPTestMessage is one message that a raw CDP endpoint sent: an answer
// (ID set) or an event (Method set).
type CDPTestMessage struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params"`
	Result    json.RawMessage `json:"result"`
	SessionID string          `json:"sessionId"`
	Error     *struct {
		Code    int64  `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// CDPTestClient speaks CDP to a raw CDP endpoint for a test. It keeps every
// message that the endpoint sent, in order, so a test can assert that an
// event came before an answer.
type CDPTestClient struct {
	t      testing.TB
	ws     *websocket.Conn
	nextID atomic.Int64

	mu       sync.Mutex
	received []CDPTestMessage
	changed  chan struct{}
	readErr  error
	done     chan struct{}
}

// DialCDPForTest connects to an endpoint URL. It returns the HTTP response
// of a refused upgrade with the error.
func DialCDPForTest(t testing.TB, url string) (*CDPTestClient, *http.Response, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), cdpTestWait)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		return nil, resp, err
	}
	ws.SetReadLimit(64 << 20)
	c := &CDPTestClient{t: t, ws: ws, changed: make(chan struct{}, 1), done: make(chan struct{})}
	go c.read()
	t.Cleanup(func() { _ = ws.CloseNow() })
	return c, resp, nil
}

func (c *CDPTestClient) read() {
	defer close(c.done)
	for {
		_, data, err := c.ws.Read(context.Background())
		c.mu.Lock()
		if err != nil {
			c.readErr = err
			c.mu.Unlock()
			c.signal()
			return
		}
		var msg CDPTestMessage
		if json.Unmarshal(data, &msg) == nil {
			c.received = append(c.received, msg)
		}
		c.mu.Unlock()
		c.signal()
	}
}

func (c *CDPTestClient) signal() {
	select {
	case c.changed <- struct{}{}:
	default:
	}
}

// waitFor waits until find finds a message among those received, and
// returns it with its index.
func (c *CDPTestClient) waitFor(what string, find func([]CDPTestMessage) (int, bool)) (CDPTestMessage, int) {
	c.t.Helper()
	deadline := time.After(cdpTestWait)
	for {
		c.mu.Lock()
		i, ok := find(c.received)
		var msg CDPTestMessage
		if ok {
			msg = c.received[i]
		}
		ended := c.readErr
		c.mu.Unlock()
		if ok {
			return msg, i
		}
		if ended != nil {
			c.t.Fatalf("the endpoint closed before %s: %v", what, ended)
		}
		select {
		case <-c.changed:
		case <-deadline:
			c.t.Fatalf("timed out waiting for %s", what)
		}
	}
}

// Send sends a call and returns its id, without waiting for the answer.
func (c *CDPTestClient) Send(sessionID, method string, params any) int64 {
	c.t.Helper()
	id := c.nextID.Add(1)
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if sessionID != "" {
		msg["sessionId"] = sessionID
	}
	c.SendRaw(msg)
	return id
}

// SendRaw sends a message as it is.
func (c *CDPTestClient) SendRaw(msg any) {
	c.t.Helper()
	data, err := json.Marshal(msg)
	require.NoError(c.t, err)
	ctx, cancel := context.WithTimeout(context.Background(), cdpTestWait)
	defer cancel()
	require.NoError(c.t, c.ws.Write(ctx, websocket.MessageText, data))
}

// Answer waits for the answer to the call id, and returns it with its index
// among the messages received.
func (c *CDPTestClient) Answer(id int64) (CDPTestMessage, int) {
	c.t.Helper()
	return c.waitFor("the answer to call "+strconv.FormatInt(id, 10), func(msgs []CDPTestMessage) (int, bool) {
		for i, msg := range msgs {
			if msg.Method == "" && msg.ID == id {
				return i, true
			}
		}
		return 0, false
	})
}

// Call sends a call and waits for its answer.
func (c *CDPTestClient) Call(sessionID, method string, params any) CDPTestMessage {
	c.t.Helper()
	msg, _ := c.Answer(c.Send(sessionID, method, params))
	return msg
}

// Events returns the events received so far, each with its index.
func (c *CDPTestClient) Events(method string) (events []CDPTestMessage, indexes []int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, msg := range c.received {
		if msg.Method == method {
			events = append(events, msg)
			indexes = append(indexes, i)
		}
	}
	return events, indexes
}

// WaitEvent waits for an event of method that match accepts.
func (c *CDPTestClient) WaitEvent(method string, match func(CDPTestMessage) bool) CDPTestMessage {
	c.t.Helper()
	msg, _ := c.waitFor("the event "+method, func(msgs []CDPTestMessage) (int, bool) {
		for i, msg := range msgs {
			if msg.Method == method && (match == nil || match(msg)) {
				return i, true
			}
		}
		return 0, false
	})
	return msg
}

// WaitClosed waits for the endpoint to close the connection and returns the
// read's error, a websocket.CloseError when a close frame came.
func (c *CDPTestClient) WaitClosed() error {
	c.t.Helper()
	select {
	case <-c.done:
	case <-time.After(cdpTestWait):
		c.t.Fatal("the endpoint did not close the connection")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.readErr
}

// Close closes the connection from the client's side.
func (c *CDPTestClient) Close() {
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

// ---- Tests against the in-process fake browser ---------------------------------

// openCDPSession opens an agent's session ready for raw CDP, and returns
// an endpoint URL.
func openCDPSession(t *testing.T, f *sessionFixture, tabID string) (*Session, string) {
	t.Helper()
	s := f.session(tabID, "agent-tab")
	f.open(s)

	resp, err := s.OpenCDPEndpoint(t.Context(), Actor{AgentTabID: "agent-tab"})
	require.NoError(t, err)
	return s, resp.GetWsUrl()
}

// requireClosedWith asserts that the endpoint closed the client's connection
// with reason.
func requireClosedWith(t *testing.T, c *CDPTestClient, reason string) {
	t.Helper()
	err := c.WaitClosed()
	var closeErr websocket.CloseError
	require.ErrorAs(t, err, &closeErr)
	assert.Equal(t, websocket.StatusGoingAway, closeErr.Code)
	assert.Equal(t, reason, closeErr.Reason)
}

// activityVerbs reads the verbs of a session's activity log, with their
// results, as "verb: result".
func activityVerbs(t *testing.T, s *Session) []string {
	t.Helper()
	res, err := s.Activity(&leapmuxv1.BrowserActivityQuery{Limit: maxActivityLimit})
	require.NoError(t, err)
	var out []string
	for _, e := range res.GetEntries() {
		out = append(out, e.GetVerb()+": "+e.GetResult())
	}
	return out
}

// managerHolds is the number of holds of every tab of m.
func managerHolds(m *Manager) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	total := 0
	for _, n := range m.holds {
		total += n
	}
	return total
}

func TestCdpProxyOpenRefusals(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-refusals", "agent-tab")
	agent := Actor{AgentTabID: "other-agent"}
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	_, err := s.OpenCDPEndpoint(t.Context(), agent)
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, msgRawCDPUserControls, refused.Message)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	resp, err := s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err)
	require.NotEmpty(t, resp.GetWsUrl())
	s.close()
	_, err = s.OpenCDPEndpoint(t.Context(), agent)
	require.ErrorIs(t, err, errSessionClosed)
}

func TestCdpProxyEndpointURLs(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	f := newSessionFixture(t, clock)
	s := f.session("tab-urls", "agent-tab")
	defer f.m.Hold("tab-urls")()

	agent := Actor{AgentTabID: "agent-tab"}

	first, err := s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err)
	assert.Equal(t, clock.Now().Add(time.Hour).UnixMilli(), first.GetExpiresUnixMs(), "a URL admits a client for an hour")
	second, err := s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err)
	assert.NotEqual(t, first.GetWsUrl(), second.GetWsUrl(), "each URL has its own token")
	firstToken := first.GetWsUrl()[strings.LastIndex(first.GetWsUrl(), "/")+1:]
	secondToken := second.GetWsUrl()[strings.LastIndex(second.GetWsUrl(), "/")+1:]
	assert.Len(t, firstToken, 43, "32 random bytes in base64url")
	base := strings.TrimSuffix(first.GetWsUrl(), firstToken)
	assert.Equal(t, base, strings.TrimSuffix(second.GetWsUrl(), secondToken), "one endpoint serves both")
	assert.True(t, strings.HasSuffix(base, cdpPathPrefix), base)

	refusedWith404 := func(url string) {
		t.Helper()
		_, resp, err := DialCDPForTest(t, url)
		require.Error(t, err, url)
		require.NotNil(t, resp, url)
		assert.Equal(t, http.StatusNotFound, resp.StatusCode, url)
	}
	refusedWith404(base + "wrong-token")
	refusedWith404(base)
	refusedWith404(strings.TrimSuffix(base, cdpPathPrefix) + "/json/version")
	refusedWith404(base + firstToken + "x")

	// 61 minutes later, the URL admits no client.
	clock.Advance(61 * time.Minute).MustWait(testutil.DeadlineContext(t))
	refusedWith404(first.GetWsUrl())
	refusedWith404(second.GetWsUrl())
}

func TestCdpProxyRefusesAHostThatIsNotLoopback(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		host string
		ok   bool
	}{
		{"127.0.0.1:9222", true},
		{"localhost:9222", true},
		{"LOCALHOST:9222", true},
		{"[::1]:9222", true},
		{"127.0.0.1", true},
		{"evil.example:9222", false},
		{"192.168.1.5:9222", false},
		{"", false},
	} {
		assert.Equal(t, tc.ok, loopbackHost(tc.host), tc.host)
	}
}

func TestCdpProxyClientLifecycle(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-life")
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)

	// Browser.getVersion comes from the browser; the proxy's own browser
	// target stands in for Chromium's.
	version := client.Call("", "Browser.getVersion", nil)
	require.Nil(t, version.Error)
	assert.JSONEq(t, `{"product":"FakeChrome/1.0","protocolVersion":"1.3"}`, string(version.Result))
	info := client.Call("", "Target.getTargetInfo", nil)
	require.Nil(t, info.Error)
	var browserTarget struct {
		TargetInfo struct {
			Type     string `json:"type"`
			TargetID string `json:"targetId"`
		} `json:"targetInfo"`
	}
	require.NoError(t, json.Unmarshal(info.Result, &browserTarget))
	assert.Equal(t, "browser", browserTarget.TargetInfo.Type)
	again := client.Call("", "Target.getTargetInfo", map[string]any{"targetId": browserTarget.TargetInfo.TargetID})
	assert.JSONEq(t, string(info.Result), string(again.Result), "the browser target answers by its own id too")
	assert.Equal(t, 1, managerHolds(f.m), "a connected client holds the session")

	download := client.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "allowAndName", "eventsEnabled": true})
	require.Nil(t, download.Error)
	assert.JSONEq(t, `{}`, string(download.Result))
	assert.Equal(t, 1, f.server.called("Browser.setDownloadBehavior"), "the proxy changes nothing: the session's own call at its open is the only one")
	own := client.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "browserContextId": contextOf(s)})
	assert.Nil(t, own.Error, "the session's own context")
	other := client.Call("", "Browser.setDownloadBehavior", map[string]any{"behavior": "deny", "browserContextId": "ctx-other"})
	require.NotNil(t, other.Error)
	assert.Contains(t, other.Error.Message, "reaches beyond this browser tab")

	for _, method := range []string{"Target.createBrowserContext", "Browser.close", "Target.attachToBrowserTarget", "SystemInfo.getInfo", "Target.sendMessageToTarget"} {
		refused := client.Call("", method, map[string]any{})
		require.NotNil(t, refused.Error, method)
		assert.Equal(t, int64(cdpCodeServerError), refused.Error.Code, method)
	}
	assert.Equal(t, 1, f.server.called("Target.createBrowserContext"), "the refused call never reached the browser: the session's own open is the only one")
	assert.Zero(t, f.server.called("Browser.close"))

	unknown := client.Call("guessed-session", "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, unknown.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), unknown.Error.Code, "a session that the proxy did not attach")
	leapmuxSession := pageOf(t, s, "p1").sessionID
	stolen := client.Call(leapmuxSession, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, stolen.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), stolen.Error.Code, "LeapMux's own page session is not the client's")

	// A malformed message gets an error, and the connection lives on.
	client.SendRaw(map[string]any{"method": "Browser.getVersion"})
	noID, _ := client.Answer(0)
	require.NotNil(t, noID.Error)
	assert.Equal(t, int64(cdpCodeInvalidRequest), noID.Error.Code)
	badParams := client.Call("", "Target.getTargetInfo", "not an object")
	require.NotNil(t, badParams.Error)
	assert.Equal(t, int64(cdpCodeInvalidParams), badParams.Error.Code)

	client.Close()
	require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "the client's end releases its hold")
	verbs := activityVerbs(t, s)
	require.NotEmpty(t, verbs)
	assert.Equal(t, cdpVerbConnected+": ok", verbs[0])
	assert.Equal(t, cdpVerbDisconnected+": ok", verbs[len(verbs)-1], "a client's own close ends with ok")
	assert.Contains(t, verbs, "raw CDP Target.getTargetInfo: ok")
	assert.Contains(t, verbs, "raw CDP Target.createBrowserContext: LeapMux's CDP endpoint refuses Target.createBrowserContext: it reaches beyond this browser tab")
	assert.NotContains(t, strings.Join(verbs, "\n"), "Browser.getVersion", "only Target calls are logged")
}

// fakeContextTargets makes the fake browser answer Target.getTargets and
// Target.getTargetInfo with the session's pages, in its browser context.
func fakeContextTargets(f *sessionFixture, s *Session) {
	// The hooks below hold the session's mutex, so this reads the context id
	// without contextOf, which takes it again.
	infoOf := func(p *Page) map[string]any {
		return map[string]any{"targetId": string(p.targetID), "type": "page", "title": "", "url": "about:blank", "attached": true, "canAccessOpener": false, "browserContextId": string(s.contextID)}
	}
	f.server.hook("Target.getTargets", func(json.RawMessage) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		infos := []any{map[string]any{"targetId": "other-page", "type": "page", "title": "", "url": "about:blank", "attached": true, "canAccessOpener": false, "browserContextId": "ctx-other"}}
		for _, p := range s.readyPagesLocked() {
			infos = append(infos, infoOf(p))
		}
		return map[string]any{"targetInfos": infos}, nil
	})
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, page := range s.pages {
			if string(page.targetID) == p.TargetID {
				return map[string]any{"targetInfo": infoOf(page)}, nil
			}
		}
		if p.TargetID == "other-page" {
			return map[string]any{"targetInfo": map[string]any{"targetId": "other-page", "type": "page", "url": "about:blank", "browserContextId": "ctx-other"}}, nil
		}
		return nil, errors.New("No target with given id found")
	})
}

func TestCdpProxyAutoAttachesOnlyTheSessionsPages(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-attach")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)

	targets := client.Call("", "Target.getTargets", nil)
	require.Nil(t, targets.Error)
	var listed struct {
		TargetInfos []struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfos"`
	}
	require.NoError(t, json.Unmarshal(targets.Result, &listed))
	require.Len(t, listed.TargetInfos, 1, "the other context's page is left out")
	assert.Equal(t, string(pageOf(t, s, "p1").targetID), listed.TargetInfos[0].TargetID)

	refusedFlat := client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": false})
	require.NotNil(t, refusedFlat.Error, "a session that is not flat would need Target.sendMessageToTarget")
	id := client.Send("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true})
	answer, answerAt := client.Answer(id)
	require.Nil(t, answer.Error)
	attached, at := client.Events("Target.attachedToTarget")
	require.Len(t, attached, 1, "one page, in the session's context")
	assert.Less(t, at[0], answerAt, "the event comes before the answer, as Chromium sends it")
	var ev struct {
		SessionID  string `json:"sessionId"`
		TargetInfo struct {
			TargetID string `json:"targetId"`
		} `json:"targetInfo"`
		WaitingForDebugger bool `json:"waitingForDebugger"`
	}
	require.NoError(t, json.Unmarshal(attached[0].Params, &ev))
	assert.Equal(t, string(pageOf(t, s, "p1").targetID), ev.TargetInfo.TargetID)
	assert.False(t, ev.WaitingForDebugger)

	// A message on the attached session reaches the browser on that session,
	// and the answer identifies it.
	evaluated := client.Call(ev.SessionID, "Runtime.evaluate", map[string]any{"expression": "1+1"})
	require.Nil(t, evaluated.Error)
	assert.Equal(t, ev.SessionID, evaluated.SessionID)

	// The other context's page is unreachable at the browser level.
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"Target.attachToTarget", map[string]any{"targetId": "other-page", "flatten": true}},
		{"Target.getTargetInfo", map[string]any{"targetId": "other-page"}},
		{"Target.closeTarget", map[string]any{"targetId": "other-page"}},
		{"Target.activateTarget", map[string]any{"targetId": "other-page"}},
		{"Target.createTarget", map[string]any{"url": "about:blank", "browserContextId": "ctx-other"}},
	} {
		refused := client.Call("", call.method, call.params)
		require.NotNil(t, refused.Error, call.method)
	}
	assert.Zero(t, f.server.called("Target.closeTarget"), "no close reached the browser")

	// The browser-level detach of the client's session forgets it.
	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": ev.SessionID, "targetId": ev.TargetInfo.TargetID})
	client.WaitEvent("Target.detachedFromTarget", nil)
	gone := client.Call(ev.SessionID, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, gone.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), gone.Error.Code)
}

func TestCdpProxyCreateTargetOpensAPageOfTheSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-create")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}).Error)

	id := client.Send("", "Target.createTarget", map[string]any{"url": "about:blank"})
	answer, answerAt := client.Answer(id)
	require.Nil(t, answer.Error)
	var created struct {
		TargetID string `json:"targetId"`
	}
	require.NoError(t, json.Unmarshal(answer.Result, &created))
	state := s.State()
	require.Len(t, state.GetPages(), 2, "the new page is a page of the session")
	assert.Equal(t, "p2", state.GetActivePageId())
	assert.Equal(t, created.TargetID, string(pageOf(t, s, "p2").targetID))
	attached, at := client.Events("Target.attachedToTarget")
	require.Len(t, attached, 2)
	assert.Contains(t, string(attached[1].Params), created.TargetID)
	assert.Less(t, at[1], answerAt, "the new page's session comes before the answer, as Playwright's newPage expects")

	activated := client.Call("", "Target.activateTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID)})
	require.Nil(t, activated.Error)
	assert.Equal(t, "p1", s.ActivePageID())

	closed := client.Call("", "Target.closeTarget", map[string]any{"targetId": created.TargetID})
	require.Nil(t, closed.Error)
	assert.JSONEq(t, `{"success":true}`, string(closed.Result))
	require.Len(t, s.State().GetPages(), 1)
	last := client.Call("", "Target.closeTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID)})
	require.NotNil(t, last.Error, "the session keeps its last page")

	// The page limit holds for a raw client too.
	for len(s.State().GetPages()) < MaxPages {
		require.Nil(t, client.Call("", "Target.createTarget", map[string]any{"url": "about:blank", "background": true}).Error)
	}
	assert.Equal(t, "p1", s.ActivePageID(), "a page in the background leaves the active page")
	full := client.Call("", "Target.createTarget", map[string]any{"url": "about:blank"})
	require.NotNil(t, full.Error)
	assert.Contains(t, full.Error.Message, "at most 16 pages")
	refusedURL := client.Call("", "Target.createTarget", map[string]any{"url": "chrome://settings"})
	require.NotNil(t, refusedURL.Error)

	verbs := activityVerbs(t, s)
	assert.Contains(t, verbs, "raw CDP Target.createTarget: ok")
	assert.Contains(t, verbs, "raw CDP Target.closeTarget: ok")
}

func TestCdpProxyPageSessionFilter(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		method string
		params string
		refuse bool
	}{
		{"Target.setAutoAttach", `{"autoAttach":true,"flatten":true}`, false},
		{"Target.setAutoAttach", `{"autoAttach":true,"flatten":false}`, true},
		{"Target.setAutoAttach", `{"autoAttach":true}`, true},
		{"Target.setAutoAttach", `{"autoAttach":false}`, false},
		{"Target.setAutoAttach", `[]`, true},
		{"Target.getTargets", ``, true},
		{"Target.attachToTarget", `{"targetId":"X"}`, true},
		{"Target.closeTarget", `{"targetId":"X"}`, true},
		{"Target.createTarget", `{"url":"about:blank"}`, true},
		{"Target.sendMessageToTarget", `{"message":"{}"}`, true},
		{"Target.createBrowserContext", `{}`, true},
		{"Browser.crash", ``, true},
		{"Browser.getVersion", ``, true},
		{"Browser.setDownloadBehavior", `{"behavior":"deny"}`, true},
		{"SystemInfo.getProcessInfo", ``, true},
		{"Page.setDownloadBehavior", `{"behavior":"deny"}`, true},
		{"Storage.clearDataForOrigin", `{"origin":"https://a.example","storageTypes":"all"}`, true},
		{"Storage.getCookies", `{"browserContextId":"ctx-other"}`, true},
		{"Storage.getCookies", `{"browserContextId":""}`, true},
		{"Storage.getCookies", `[1]`, true},
		{"Storage.getCookies", `null`, true},
		{"Storage.getCookies", ``, true},
		// Domains that a page session of the pipe's client reaches across the
		// browser (Probe results: PWA.getOsAppState crashed the browser, and
		// Extensions, Tracing, Cast and Memory answered).
		{"PWA.getOsAppState", `{"manifestId":"https://a.example/m.json"}`, true},
		{"Extensions.getStorageItems", `{"id":"x","storageArea":"local"}`, true},
		{"Tracing.start", `{}`, true},
		{"Cast.enable", `{}`, true},
		{"Memory.getBrowserSamplingProfile", ``, true},
		{"Tethering.bind", `{"port":9222}`, true},
		{"Security.setIgnoreCertificateErrors", `{"ignore":true}`, true},
		{"Storage.clearCookies", `{}`, true},
		{"DeviceAccess.enable", ``, true},
		{"Autofill.enable", ``, true},
		{"Runtime.evaluate", `{"expression":"1"}`, false},
		{"Page.navigate", `{"url":"http://localhost/"}`, false},
		{"Page.navigate", `{"url":"https://example.com/a"}`, false},
		{"Page.navigate", `{"url":"about:blank"}`, false},
		// A page's own script cannot load these; a raw client may not either.
		{"Page.navigate", `{"url":"file:///etc/passwd"}`, true},
		{"Page.navigate", `{"url":"chrome://settings"}`, true},
		{"Page.navigate", `{"url":"javascript:alert(1)"}`, true},
		{"Page.navigate", `{"url":"data:text/html,<p>x</p>"}`, true},
		{"Page.navigate", `{"url":"https://abc.doc.leapmux.invalid/index.html"}`, true},
		{"Page.navigate", `{"url":""}`, true},
		{"Page.navigate", `[1]`, true},
		{"Input.dispatchMouseEvent", `{"type":"mousePressed","x":1,"y":1}`, false},
		// The Worker owns the page's input guard (window.go).
		{"Input.setIgnoreInputEvents", `{"ignore":false}`, true},
		{"Input.setIgnoreInputEvents", `{"ignore":true}`, true},
		{"Input.insertText", `{"text":"a"}`, false},
	} {
		got := pageMethodRefusal(tc.method, json.RawMessage(tc.params), false)
		if tc.refuse {
			assert.Error(t, got, "%s %s", tc.method, tc.params)
		} else {
			assert.NoError(t, got, "%s %s", tc.method, tc.params)
		}
	}
	assert.NoError(t, pageMethodRefusal("Page.navigate", json.RawMessage(`{"url":"https://abc.doc.leapmux.invalid/index.html"}`), true))
}

func TestCdpProxyRefusesForbiddenMethodsOnAPageSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-filter")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID), "flatten": true})
	require.Nil(t, attached.Error)
	var result struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &result))
	client.WaitEvent("Target.attachedToTarget", nil)

	for _, method := range []string{"Target.getTargets", "Target.attachToTarget", "Browser.crash", "Page.setDownloadBehavior"} {
		refused := client.Call(result.SessionID, method, map[string]any{})
		require.NotNil(t, refused.Error, method)
		assert.Contains(t, refused.Error.Message, "on a page session", method)
		assert.Equal(t, result.SessionID, refused.SessionID)
	}
	assert.Zero(t, f.server.called("Browser.crash"), "a refused method never reaches the browser")

	const unclassified = "Page.unclassifiedTestMethod"
	refused := client.Call(result.SessionID, unclassified, nil)
	assert.Zero(t, f.server.called(unclassified), "an unclassified method never reaches the browser")
	if assert.NotNil(t, refused.Error) {
		assert.Equal(t, int64(cdpCodeServerError), refused.Error.Code)
		assert.Contains(t, refused.Error.Message, "on a page session")
		assert.Equal(t, result.SessionID, refused.SessionID)
	}

	// A child that Chromium auto-attached to the page session becomes the
	// client's, and its detach takes it away.
	require.Nil(t, client.Call(result.SessionID, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}).Error)
	f.server.emit(result.SessionID, "Target.attachedToTarget", map[string]any{"sessionId": "child-1", "targetInfo": map[string]any{"targetId": "iframe-1", "type": "iframe", "browserContextId": contextOf(s)}, "waitingForDebugger": true})
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return m.SessionID == result.SessionID })
	resumed := client.Call("child-1", "Runtime.runIfWaitingForDebugger", nil)
	require.Nil(t, resumed.Error, "the child is the client's")
	f.server.emit(result.SessionID, "Target.detachedFromTarget", map[string]any{"sessionId": "child-1"})
	client.WaitEvent("Target.detachedFromTarget", func(m CDPTestMessage) bool { return m.SessionID == result.SessionID })
	gone := client.Call("child-1", "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, gone.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), gone.Error.Code)
}

// A client detaches the sessions that the proxy attached for it, as
// Playwright does with a worker that it does not follow; every other detach
// is refused before it reaches the browser.
func TestCdpProxyDetachesOnlyTheClientsOwnSessions(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-detach")
	fakeContextTargets(f, s)
	var mu sync.Mutex
	var detached []string
	f.server.observe("Target.detachFromTarget", func(params json.RawMessage) {
		var p struct {
			SessionID string `json:"sessionId"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		detached = append(detached, p.SessionID)
		mu.Unlock()
	})
	browserDetaches := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(detached)
	}
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID), "flatten": true})
	require.Nil(t, attached.Error)
	var result struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &result))
	root := result.SessionID
	client.WaitEvent("Target.attachedToTarget", nil)
	require.Nil(t, client.Call(root, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}).Error)
	f.server.emit(root, "Target.attachedToTarget", map[string]any{"sessionId": "child-1", "targetInfo": map[string]any{"targetId": "worker-1", "type": "worker", "browserContextId": contextOf(s)}, "waitingForDebugger": true})
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return m.SessionID == root })

	// Refused: a session that the client does not own, at either level, a
	// child at the browser level, the page's own session from the page, and a
	// detach that states no session.
	for _, tc := range []struct {
		on, detach string
	}{
		{"", "guessed-session"},
		{"", pageOf(t, s, "p1").sessionID},
		{"", "child-1"},
		{root, "guessed-session"},
		{root, root},
	} {
		refused := client.Call(tc.on, "Target.detachFromTarget", map[string]any{"sessionId": tc.detach})
		require.NotNil(t, refused.Error, "detach %q on %q", tc.detach, tc.on)
		assert.Equal(t, int64(cdpCodeSessionNotFound), refused.Error.Code, "detach %q on %q", tc.detach, tc.on)
	}
	noSession := client.Call("", "Target.detachFromTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID)})
	require.NotNil(t, noSession.Error)
	assert.Equal(t, int64(cdpCodeInvalidParams), noSession.Error.Code, "the proxy detaches by sessionId only")
	assert.Empty(t, browserDetaches(), "no refused detach reaches the browser")

	// The page's own child: the call goes to the browser on the page's session.
	child := client.Call(root, "Target.detachFromTarget", map[string]any{"sessionId": "child-1"})
	require.Nil(t, child.Error)
	assert.Equal(t, root, child.SessionID)
	assert.Equal(t, []string{"child-1"}, browserDetaches())

	// The client's own page session: the browser detaches it and says so, and
	// the proxy forgets it.
	own := client.Call("", "Target.detachFromTarget", map[string]any{"sessionId": root})
	require.Nil(t, own.Error)
	assert.Equal(t, []string{"child-1", root}, browserDetaches())
	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": root})
	client.WaitEvent("Target.detachedFromTarget", func(m CDPTestMessage) bool { return m.SessionID == "" })
	gone := client.Call(root, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, gone.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), gone.Error.Code, "a detached session is no longer the client's")
	assert.Contains(t, activityVerbs(t, s), "raw CDP Target.detachFromTarget: ok")
}

func TestCdpProxyDisconnects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		end    func(f *sessionFixture, s *Session)
		reason string
		// keepsEndpoint is true when the URL admits a client again.
		keepsEndpoint bool
	}{
		{"take control", func(_ *sessionFixture, s *Session) {
			s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
		}, cdpReasonUserTookControl, false},
		{"tab close", func(f *sessionFixture, s *Session) { f.m.CloseSession(s.UserID(), s.TabID()) }, cdpReasonTabClosed, false},
		// The archive suspends the tab; a client that connected again would
		// reopen it in the archived workspace.
		{"archive suspend", func(f *sessionFixture, s *Session) { f.m.SuspendSession(s.TabID()) }, cdpReasonSuspended, false},
		{"browser stop", func(_ *sessionFixture, s *Session) { s.suspend("") }, cdpReasonBrowserStopped, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			s, url := openCDPSession(t, f, "tab-end")
			client, _, err := DialCDPForTest(t, url)
			require.NoError(t, err)
			require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)

			tc.end(f, s)
			requireClosedWith(t, client, tc.reason)
			require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "the hold ends")
			verbs := activityVerbs(t, s)
			assert.Equal(t, cdpVerbDisconnected+": "+tc.reason, verbs[len(verbs)-1])

			again, resp, err := DialCDPForTest(t, url)
			if tc.keepsEndpoint {
				require.NoError(t, err, "the URL admits a client again")
				require.Nil(t, again.Call("", "Browser.getVersion", nil).Error, "the session reopened for it")
				return
			}
			require.Error(t, err, "the endpoint closed")
			if resp != nil {
				assert.Equal(t, http.StatusNotFound, resp.StatusCode)
			}
		})
	}
}

// TestCdpProxyForwardsNothingAfterTheUserTookControl: the control change
// returns only after the client's gate closed, so a message that the client
// sends afterwards never reaches the browser.
func TestCdpProxyForwardsNothingAfterTheUserTookControl(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-gate")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": string(pageOf(t, s, "p1").targetID), "flatten": true})
	require.Nil(t, attached.Error)
	var result struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &result))

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	before := f.server.called("Input.dispatchMouseEvent")
	// The connection may already be closing; a send that fails is fine.
	data, err := json.Marshal(map[string]any{"id": 99, "sessionId": result.SessionID, "method": "Input.dispatchMouseEvent", "params": map[string]any{"type": "mousePressed", "x": 1, "y": 1}})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), cdpTestWait)
	defer cancel()
	_ = client.ws.Write(ctx, websocket.MessageText, data)
	requireClosedWith(t, client, cdpReasonUserTookControl)
	require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "the client's end releases its hold")
	assert.Equal(t, before, f.server.called("Input.dispatchMouseEvent"), "no input reached the browser after the take of control")
	assert.Positive(t, f.server.called("Target.detachFromTarget"), "the client's sessions were detached")
}

// attachClientToPage attaches the client to a page of the session at the
// browser level and returns the client's session id.
func attachClientToPage(t *testing.T, client *CDPTestClient, s *Session, pageID string) string {
	t.Helper()
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": string(pageOf(t, s, pageID).targetID), "flatten": true})
	require.Nil(t, attached.Error)
	var result struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &result))
	require.NotEmpty(t, result.SessionID)
	return result.SessionID
}

// flushRelayedEvents makes a round trip of a forwarded call on one of the
// client's sessions. The proxy relays the browser's messages in the order of
// the pipe, so when the answer arrives, every event that the fake sent before
// the call reached the client, or was dropped.
func flushRelayedEvents(t *testing.T, client *CDPTestClient, sessionID string) {
	t.Helper()
	require.Nil(t, client.Call(sessionID, "Runtime.evaluate", map[string]any{"expression": "1"}).Error)
}

// targetInfoOf is the target info of a target in a browser context.
func targetInfoOf(targetID, kind, contextID string) map[string]any {
	return map[string]any{"targetInfo": map[string]any{
		"targetId": targetID, "type": kind, "title": "", "url": "about:blank",
		"attached": false, "canAccessOpener": false, "browserContextId": contextID,
	}}
}

// eventTargetIDs lists the targetId of each event of method that the client
// received, in order; for a targetCreated or a targetInfoChanged, the id in its
// targetInfo.
func eventTargetIDs(t *testing.T, client *CDPTestClient, method string) []string {
	t.Helper()
	events, _ := client.Events(method)
	var ids []string
	for _, ev := range events {
		var params struct {
			TargetID   string `json:"targetId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
			} `json:"targetInfo"`
		}
		require.NoError(t, json.Unmarshal(ev.Params, &params))
		if params.TargetInfo.TargetID != "" {
			ids = append(ids, params.TargetInfo.TargetID)
		} else {
			ids = append(ids, params.TargetID)
		}
	}
	return ids
}

// A discovering client hears of the targets of the session's browser context
// only: each one once with Target.targetCreated, then their changes and their
// ends. The targets of another context stay with the proxy.
func TestCdpProxyDiscoversTheTargetsOfItsContextOnly(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-discover")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	p1Target := string(pageOf(t, s, "p1").targetID)
	ctxID := contextOf(s)

	id := client.Send("", "Target.setDiscoverTargets", map[string]any{"discover": true})
	answer, answerAt := client.Answer(id)
	require.Nil(t, answer.Error)
	created, at := client.Events("Target.targetCreated")
	require.Len(t, created, 1, "the page of the session's context, and not the other context's")
	assert.Contains(t, string(created[0].Params), p1Target)
	assert.Less(t, at[0], answerAt, "the context's targets are listed before the answer, as Chromium does")

	// A target without an opener: the session itself leaves it alone.
	f.server.emit("", "Target.targetCreated", targetInfoOf("sw-1", "service_worker", ctxID))
	f.server.emit("", "Target.targetCreated", targetInfoOf("other-sw", "service_worker", "ctx-other"))
	f.server.emit("", "Target.targetCreated", targetInfoOf("sw-1", "service_worker", ctxID))
	f.server.emit("", "Target.targetInfoChanged", targetInfoOf("sw-1", "service_worker", ctxID))
	f.server.emit("", "Target.targetInfoChanged", targetInfoOf("other-sw", "service_worker", "ctx-other"))
	// A change of a target that the client never heard of lists it first.
	f.server.emit("", "Target.targetInfoChanged", targetInfoOf("sw-2", "service_worker", ctxID))
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": "other-sw"})
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": "sw-1"})
	f.server.emit("", "Target.targetCrashed", map[string]any{"targetId": "sw-2", "status": "crashed", "errorCode": 1})
	flushRelayedEvents(t, client, root)
	assert.Equal(t, []string{p1Target, "sw-1", "sw-2"}, eventTargetIDs(t, client, "Target.targetCreated"), "each target of the context once, and nothing of the other context")
	assert.Equal(t, []string{"sw-1"}, eventTargetIDs(t, client, "Target.targetInfoChanged"))
	assert.Equal(t, []string{"sw-1"}, eventTargetIDs(t, client, "Target.targetDestroyed"))
	assert.Equal(t, []string{"sw-2"}, eventTargetIDs(t, client, "Target.targetCrashed"))

	// The end of the discovery stops the target events.
	require.Nil(t, client.Call("", "Target.setDiscoverTargets", map[string]any{"discover": false}).Error)
	f.server.emit("", "Target.targetCreated", targetInfoOf("sw-3", "service_worker", ctxID))
	flushRelayedEvents(t, client, root)
	assert.Equal(t, []string{p1Target, "sw-1", "sw-2"}, eventTargetIDs(t, client, "Target.targetCreated"))

	// A discovery that starts again lists every target again.
	require.Nil(t, client.Call("", "Target.setDiscoverTargets", map[string]any{"discover": true}).Error)
	assert.Equal(t, []string{p1Target, "sw-1", "sw-2", p1Target}, eventTargetIDs(t, client, "Target.targetCreated"))
	assert.Contains(t, activityVerbs(t, s), "raw CDP Target.setDiscoverTargets: ok")
}

func TestCdpProxyDiscoveryDoesNotAnnounceADestroyedTargetFromTheInitialList(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-discover-stale")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	targetID := string(pageOf(t, s, "p1").targetID)
	contextID := contextOf(s)
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	finishList := sync.OnceFunc(func() { close(release) })
	t.Cleanup(finishList)
	f.server.hook("Target.getTargets", func(json.RawMessage) (any, error) {
		started <- struct{}{}
		<-release
		return map[string]any{"targetInfos": []any{
			targetInfoOf(targetID, "page", contextID)["targetInfo"],
			targetInfoOf("old-worker", "service_worker", contextID)["targetInfo"],
		}}, nil
	})

	id := client.Send("", "Target.setDiscoverTargets", map[string]any{"discover": true})
	<-started
	f.server.emit("", "Target.targetDestroyed", map[string]any{"targetId": "old-worker"})
	f.server.emit(root, "Runtime.executionContextsCleared", map[string]any{})
	client.WaitEvent("Runtime.executionContextsCleared", nil)
	finishList()

	answer, _ := client.Answer(id)
	require.Nil(t, answer.Error)
	assert.Equal(t, []string{targetID}, eventTargetIDs(t, client, "Target.targetCreated"))
}

// The browser-level auto-attach attaches each page of the context once, and
// nothing else: a later page, but not a worker, a page of another context, or
// a page that it already attached; and nothing after it is turned off.
func TestCdpProxyAutoAttachesALaterPageOnce(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-auto-later")
	fakeContextTargets(f, s)
	ctxID := contextOf(s)
	// The browser also knows the later page, in the session's context.
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		if p.TargetID == "later-page" || p.TargetID == "later-page-2" {
			return targetInfoOf(p.TargetID, "page", ctxID), nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, page := range s.pages {
			if string(page.targetID) == p.TargetID {
				return targetInfoOf(p.TargetID, "page", ctxID), nil
			}
		}
		return nil, errors.New("No target with given id found")
	})
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}).Error)
	_, attachedAtStart := client.Events("Target.attachedToTarget")
	require.Len(t, attachedAtStart, 1)
	root := attachClientToPage(t, client, s, "p1")
	attachesBefore := f.server.called("Target.attachToTarget")

	f.server.emit("", "Target.targetCreated", targetInfoOf("later-page", "page", ctxID))
	f.server.emit("", "Target.targetCreated", targetInfoOf("later-page", "page", ctxID))
	f.server.emit("", "Target.targetCreated", targetInfoOf("later-worker", "worker", ctxID))
	f.server.emit("", "Target.targetCreated", targetInfoOf("other-page-2", "page", "ctx-other"))
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return strings.Contains(string(m.Params), "later-page") })
	flushRelayedEvents(t, client, root)
	assert.Equal(t, 1, f.server.called("Target.attachToTarget")-attachesBefore, "the later page is attached once, and nothing else")
	attached, _ := client.Events("Target.attachedToTarget")
	assert.Len(t, attached, 3, "the first page twice (auto-attach and attachToTarget), and the later page once")

	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": false}).Error, "turning it off needs no flatten")
	f.server.emit("", "Target.targetCreated", targetInfoOf("later-page-2", "page", ctxID))
	flushRelayedEvents(t, client, root)
	assert.Equal(t, 1, f.server.called("Target.attachToTarget")-attachesBefore, "nothing is attached after the auto-attach is off")
}

// An auto-attach that fails leaves the call that caused it unharmed: the page
// that a client creates opens, and only its session is missing.
func TestCdpProxyCreateTargetSucceedsWhenItsAutoAttachFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-attach-fails")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}).Error)
	// The session attaches its own session to a new page first; the client's
	// attach of the same page comes second, and fails.
	var mu sync.Mutex
	attaches := map[string]int{}
	f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		attaches[p.TargetID]++
		n := attaches[p.TargetID]
		mu.Unlock()
		if n > 1 {
			return nil, errors.New("Target attach failed")
		}
		return f.server.defaultAnswer("Target.attachToTarget", params)
	})
	created := client.Call("", "Target.createTarget", map[string]any{})
	require.Nil(t, created.Error)
	require.Len(t, s.State().GetPages(), 2)
	creates := f.server.callLog("Target.createTarget")
	assert.Contains(t, string(creates[len(creates)-1].params), `"url":"about:blank"`, "a target with no url opens about:blank")
	attached, _ := client.Events("Target.attachedToTarget")
	assert.Len(t, attached, 1, "only the first page's session: the new page's attach failed")
	mu.Lock()
	defer mu.Unlock()
	assert.Contains(t, attaches, string(pageOf(t, s, "p2").targetID))
	assert.Equal(t, 2, attaches[string(pageOf(t, s, "p2").targetID)], "the client's attach of the new page was tried")
}

func TestCdpProxyAutoAttachRecoversFromATransientFailure(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-attach-recovers")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	var attempts atomic.Int32
	f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
		if attempts.Add(1) == 1 {
			return nil, errors.New("Target attach failed")
		}
		return f.server.defaultAnswer("Target.attachToTarget", params)
	})

	enable := map[string]any{"autoAttach": true, "flatten": true}
	require.Nil(t, client.Call("", "Target.setAutoAttach", enable).Error)
	initial, _ := client.Events("Target.attachedToTarget")
	require.Empty(t, initial)
	require.Nil(t, client.Call("", "Target.setAutoAttach", enable).Error)

	attached, _ := client.Events("Target.attachedToTarget")
	assert.Len(t, attached, 1, "the second request attaches the page")
	assert.Equal(t, int32(2), attempts.Load())
}

func TestCdpProxyGetTargetInfoOfAPageOfTheContext(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-info")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	p1Target := string(pageOf(t, s, "p1").targetID)

	info := client.Call("", "Target.getTargetInfo", map[string]any{"targetId": p1Target})
	require.Nil(t, info.Error)
	var got struct {
		TargetInfo struct {
			TargetID         string `json:"targetId"`
			Type             string `json:"type"`
			BrowserContextID string `json:"browserContextId"`
		} `json:"targetInfo"`
	}
	require.NoError(t, json.Unmarshal(info.Result, &got))
	assert.Equal(t, p1Target, got.TargetInfo.TargetID)
	assert.Equal(t, "page", got.TargetInfo.Type)
	assert.Equal(t, contextOf(s), got.TargetInfo.BrowserContextID, "the browser's own info, as it sent it")

	// A target that the browser does not know reads as a target that the
	// session's context does not hold.
	for _, method := range []string{"Target.getTargetInfo", "Target.attachToTarget"} {
		missing := client.Call("", method, map[string]any{"targetId": "missing-target", "flatten": true})
		require.NotNil(t, missing.Error, method)
		assert.Equal(t, int64(cdpCodeInvalidParams), missing.Error.Code, method)
		assert.Equal(t, "No target with given id found", missing.Error.Message, method)
	}
}

func TestCdpProxyGetTargetsPassesTheFilterToTheBrowser(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-filter-targets")
	fakeContextTargets(f, s)
	var mu sync.Mutex
	var seen []string
	f.server.observe("Target.getTargets", func(params json.RawMessage) {
		mu.Lock()
		seen = append(seen, string(params))
		mu.Unlock()
	})
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Target.getTargets", map[string]any{"filter": []any{map[string]any{"type": "page"}}}).Error)
	require.Nil(t, client.Call("", "Target.getTargets", map[string]any{}).Error)
	mu.Lock()
	defer mu.Unlock()
	require.Len(t, seen, 2)
	assert.JSONEq(t, `{"filter":[{"type":"page"}]}`, seen[0])
	assert.Empty(t, seen[1], "a call with no filter sends no params")
}

// Each browser-level method, and a detach on a page session, refuses params
// that it cannot read, before anything reaches the browser.
func TestCdpProxyRefusesParamsThatDoNotDecode(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-bad-params")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	before := len(f.server.callLog())
	for _, method := range []string{
		"Browser.setDownloadBehavior", "Target.getTargetInfo", "Target.getTargets", "Target.setDiscoverTargets",
		"Target.setAutoAttach", "Target.attachToTarget", "Target.createTarget", "Target.closeTarget",
		"Target.activateTarget", "Target.detachFromTarget",
	} {
		refused := client.Call("", method, "not an object")
		require.NotNil(t, refused.Error, method)
		assert.Equal(t, int64(cdpCodeInvalidParams), refused.Error.Code, method)
		assert.True(t, strings.HasPrefix(refused.Error.Message, "Invalid parameters: "), "%s: %s", method, refused.Error.Message)
	}
	refused := client.Call(root, "Target.detachFromTarget", "not an object")
	require.NotNil(t, refused.Error)
	assert.Equal(t, int64(cdpCodeInvalidParams), refused.Error.Code)
	assert.Equal(t, root, refused.SessionID)
	assert.Empty(t, f.server.callLog()[before:], "no refused call reached the browser")

	// Flat sessions only: an attach without flatten is refused.
	infosBefore := f.server.called("Target.getTargetInfo")
	for _, params := range []map[string]any{
		{"targetId": string(pageOf(t, s, "p1").targetID)},
		{"targetId": string(pageOf(t, s, "p1").targetID), "flatten": false},
	} {
		notFlat := client.Call("", "Target.attachToTarget", params)
		require.NotNil(t, notFlat.Error)
		assert.Equal(t, int64(cdpCodeInvalidParams), notFlat.Error.Code)
		assert.Contains(t, notFlat.Error.Message, "only flat sessions")
	}
	assert.Equal(t, infosBefore, f.server.called("Target.getTargetInfo"), "the flatten check comes before the browser")

	// A message with an id and no method identifies the id that it refuses.
	client.SendRaw(map[string]any{"id": 77, "params": map[string]any{}})
	noMethod, _ := client.Answer(77)
	require.NotNil(t, noMethod.Error)
	assert.Equal(t, int64(cdpCodeInvalidRequest), noMethod.Error.Code)
	assert.Equal(t, "Message must have string 'method' property", noMethod.Error.Message)
}

// The browser's own errors reach the client with their code and message: an
// error of a call that the proxy makes, and of a call that it forwards. A
// forwarded Target call that fails is logged with its error.
func TestCdpProxyPassesOnTheBrowsersErrors(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-errors")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	f.server.hook("Browser.getVersion", func(json.RawMessage) (any, error) {
		return nil, errors.New("Version unavailable")
	})
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return nil, errors.New("Execution context was destroyed.")
	})
	f.server.hook("Target.setAutoAttach", func(params json.RawMessage) (any, error) {
		if strings.Contains(string(params), "marker-fail") {
			return nil, errors.New("Auto-attach refused")
		}
		return nil, nil
	})

	version := client.Call("", "Browser.getVersion", nil)
	require.NotNil(t, version.Error)
	assert.Equal(t, int64(-32000), version.Error.Code)
	assert.Equal(t, "Version unavailable", version.Error.Message)

	evaluated := client.Call(root, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, evaluated.Error)
	assert.Equal(t, int64(-32000), evaluated.Error.Code)
	assert.Equal(t, "Execution context was destroyed.", evaluated.Error.Message)
	assert.Equal(t, root, evaluated.SessionID, "the answer identifies the session of the call")

	autoAttach := client.Call(root, "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true, "filter": []any{map[string]any{"type": "marker-fail"}}})
	require.NotNil(t, autoAttach.Error)
	assert.Equal(t, "Auto-attach refused", autoAttach.Error.Message)
	assert.Contains(t, activityVerbs(t, s), "raw CDP Target.setAutoAttach: cdp: Auto-attach refused (-32000)")

	// Each browser-level method that lists the context's targets fails with
	// the browser's list.
	f.server.hook("Target.getTargets", func(json.RawMessage) (any, error) {
		return nil, errors.New("Targets unavailable")
	})
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"Target.getTargets", nil},
		{"Target.setDiscoverTargets", map[string]any{"discover": true}},
		{"Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}},
	} {
		failed := client.Call("", call.method, call.params)
		require.NotNil(t, failed.Error, call.method)
		assert.Equal(t, "Targets unavailable", failed.Error.Message, call.method)
	}
}

// A child that Chromium attached to a page session in another browser context
// never reaches the client: the proxy resumes and detaches it.
func TestCdpProxyDropsAChildOfAnotherContext(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-drop-child")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	require.Nil(t, client.Call(root, "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": true, "flatten": true}).Error)

	// An attach that states no session is no child at all.
	f.server.emit(root, "Target.attachedToTarget", map[string]any{"targetInfo": map[string]any{"targetId": "no-session", "type": "iframe", "browserContextId": contextOf(s)}})
	f.server.emit(root, "Target.attachedToTarget", map[string]any{"sessionId": "stray-child", "targetInfo": map[string]any{"targetId": "stray-target", "type": "iframe", "browserContextId": "ctx-other"}, "waitingForDebugger": true})
	eventually(t, "the stray child's detach", func() bool {
		return len(f.server.callLog("Target.detachFromTarget")) > 0
	})
	var resumed []string
	for _, c := range f.server.callLog("Runtime.runIfWaitingForDebugger") {
		resumed = append(resumed, c.sessionID)
	}
	assert.Contains(t, resumed, "stray-child", "the child is resumed on its own session")
	detaches := f.server.callLog("Target.detachFromTarget")
	require.Len(t, detaches, 1)
	assert.Equal(t, root, detaches[0].sessionID, "the child is detached on its parent's session")
	assert.JSONEq(t, `{"sessionId":"stray-child"}`, string(detaches[0].params))

	flushRelayedEvents(t, client, root)
	attached, _ := client.Events("Target.attachedToTarget")
	for _, ev := range attached {
		assert.NotContains(t, string(ev.Params), "stray-child", "the client never hears of the child")
		assert.NotContains(t, string(ev.Params), "no-session", "nor of an attach that states no session")
	}
	refused := client.Call("stray-child", "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, refused.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), refused.Error.Code)
}

// The detach of a top-level session takes its children and their children
// with it, and the client hears of no event of them after it.
func TestCdpProxyForgetsTheDescendantsOfADetachedSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-descendants")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	other := attachClientToPage(t, client, s, "p1")
	ctxID := contextOf(s)
	// Each attach is relayed before the next event on the new session, which
	// the proxy follows only once it relayed the attach.
	f.server.emit(root, "Target.attachedToTarget", map[string]any{"sessionId": "child-1", "targetInfo": map[string]any{"targetId": "iframe-1", "type": "iframe", "browserContextId": ctxID}, "waitingForDebugger": false})
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return m.SessionID == root })
	f.server.emit("child-1", "Target.attachedToTarget", map[string]any{"sessionId": "grandchild-1", "targetInfo": map[string]any{"targetId": "worker-1", "type": "worker", "browserContextId": ctxID}, "waitingForDebugger": false})
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return m.SessionID == "child-1" })
	require.Nil(t, client.Call("grandchild-1", "Runtime.evaluate", map[string]any{"expression": "1"}).Error, "the grandchild is the client's")

	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": root})
	client.WaitEvent("Target.detachedFromTarget", func(m CDPTestMessage) bool { return m.SessionID == "" })
	for _, gone := range []string{root, "child-1", "grandchild-1"} {
		refused := client.Call(gone, "Runtime.evaluate", map[string]any{"expression": "1"})
		require.NotNil(t, refused.Error, gone)
		assert.Equal(t, int64(cdpCodeSessionNotFound), refused.Error.Code, gone)
	}
	f.server.emit("grandchild-1", "Runtime.consoleAPICalled", map[string]any{"type": "log", "args": []any{}})
	flushRelayedEvents(t, client, other)
	consoles, _ := client.Events("Runtime.consoleAPICalled")
	assert.Empty(t, consoles, "the events of a forgotten session stop")
}

// A browser-level detach of a session that is not a top-level session of the
// client stays with the proxy: the session of another client or of LeapMux,
// and a child of the client's, which detaches on its parent's session.
func TestCdpProxyRelaysOnlyTheDetachOfTheClientsOwnTopLevelSession(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-other-detach")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")
	f.server.emit(root, "Target.attachedToTarget", map[string]any{"sessionId": "child-1", "targetInfo": map[string]any{"targetId": "iframe-1", "type": "iframe", "browserContextId": contextOf(s)}, "waitingForDebugger": false})
	client.WaitEvent("Target.attachedToTarget", func(m CDPTestMessage) bool { return m.SessionID == root })

	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": pageOf(t, s, "p1").sessionID})
	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": "child-1"})
	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": "someone-else"})
	flushRelayedEvents(t, client, root)
	detached, _ := client.Events("Target.detachedFromTarget")
	assert.Empty(t, detached)
	require.Nil(t, client.Call("child-1", "Runtime.evaluate", map[string]any{"expression": "1"}).Error, "the child stays the client's")
}

func TestCdpProxyTargetOfClientSession(t *testing.T) {
	t.Parallel()
	const pageTarget target.ID = "page-1"
	reader, peer := io.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	writerReader, writer := io.Pipe()
	t.Cleanup(func() {
		_ = writer.Close()
		_ = writerReader.Close()
	})
	conn := cdpconn.NewConn(reader, writer)
	t.Cleanup(func() { _ = conn.Close() })
	c := newCDPClient(&cdpEndpoint{}, Actor{}, nil, &browserProcess{conn: conn}, "", func() {})
	t.Cleanup(func() {
		c.events.Close()
		c.cancel()
		c.writeCancel()
	})
	require.True(t, c.registerSession("root", cdpClientSession{targetID: pageTarget}))
	require.True(t, c.registerSession("child", cdpClientSession{targetID: "iframe-1", parent: "root"}))
	require.True(t, c.registerSession("grandchild", cdpClientSession{targetID: "worker-1", parent: "child"}))
	require.True(t, c.registerSession("worker", cdpClientSession{targetID: "service-worker-1"}))
	assert.False(t, c.registerSession("orphan", cdpClientSession{targetID: "iframe-2", parent: "detached-root"}))
	assert.False(t, c.registerSession("loop-a", cdpClientSession{targetID: "a", parent: "loop-b"}))

	for _, id := range []string{"root", "child", "grandchild"} {
		assert.Equal(t, pageTarget, c.targetOfClientSession(id), id)
	}
	assert.Equal(t, target.ID("service-worker-1"), c.targetOfClientSession("worker"))
	for _, id := range []string{"orphan", "loop-a", "unknown"} {
		assert.Empty(t, c.targetOfClientSession(id), id)
	}

	require.True(t, c.forgetSession("", "root"))
	for _, id := range []string{"root", "child", "grandchild"} {
		assert.Empty(t, c.targetOfClientSession(id), id)
	}
}

// Two clients of one endpoint each own their sessions: one client cannot use
// the session that the proxy attached for the other, and each sees its own
// browser target. Each holds the session until it leaves.
func TestCdpProxyKeepsTheSessionsOfTwoClientsApart(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-two-clients")
	fakeContextTargets(f, s)
	first, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	second, _, err := DialCDPForTest(t, url)
	require.NoError(t, err, "a URL admits more than one client")
	firstSession := attachClientToPage(t, first, s, "p1")
	secondSession := attachClientToPage(t, second, s, "p1")
	assert.NotEqual(t, firstSession, secondSession)

	stolen := second.Call(firstSession, "Runtime.evaluate", map[string]any{"expression": "1"})
	require.NotNil(t, stolen.Error)
	assert.Equal(t, int64(cdpCodeSessionNotFound), stolen.Error.Code)
	browserTarget := func(c *CDPTestClient) string {
		info := c.Call("", "Target.getTargetInfo", nil)
		require.Nil(t, info.Error)
		var got struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
			} `json:"targetInfo"`
		}
		require.NoError(t, json.Unmarshal(info.Result, &got))
		return got.TargetInfo.TargetID
	}
	firstTarget, secondTarget := browserTarget(first), browserTarget(second)
	assert.Regexp(t, `^[0-9A-F]{32}$`, firstTarget)
	assert.NotEqual(t, firstTarget, secondTarget, "each client has its own browser target")
	assert.Equal(t, 2, managerHolds(f.m))

	first.Close()
	require.Eventually(t, func() bool { return managerHolds(f.m) == 1 }, cdpTestWait, 10*time.Millisecond, "the first client's end releases only its hold")
	require.Nil(t, second.Call(secondSession, "Runtime.evaluate", map[string]any{"expression": "1"}).Error, "the second client works on")
	// The first client's sessions were detached from the browser.
	detached := false
	for _, c := range f.server.callLog("Target.detachFromTarget") {
		if strings.Contains(string(c.params), firstSession) {
			detached = true
		}
	}
	assert.True(t, detached, "the first client's session was detached when it left")
}

// The endpoint answers only a request that specifies a loopback host, so a page
// that a DNS rebinding points at 127.0.0.1 cannot reach it with a token.
func TestCdpProxyRefusesARequestForAnotherHost(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	_, url := openCDPSession(t, f, "tab-rebind")
	httpURL := "http" + strings.TrimPrefix(url, "ws")
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, httpURL, nil)
	require.NoError(t, err)
	req.Host = "rebound.example:80"
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	assert.Zero(t, managerHolds(f.m), "a refused request takes no hold")

	// A plain request with the right host and token is no WebSocket: it is
	// refused, and its hold ends.
	plain, err := http.Get(httpURL)
	require.NoError(t, err)
	_ = plain.Body.Close()
	assert.NotEqual(t, http.StatusSwitchingProtocols, plain.StatusCode)
	assert.NotEqual(t, http.StatusNotFound, plain.StatusCode, "the token admitted the request")
	require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "the refused upgrade releases its hold")

	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err, "the URL still admits a client")
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)
}

// A client whose session cannot open gets 503 with the reason, and holds
// nothing.
func TestCdpProxyAnswersAClientWhoseSessionCannotOpen(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-cannot-open")
	s.suspend("")
	f.server.hook("Target.createBrowserContext", func(json.RawMessage) (any, error) {
		return nil, errors.New("Failed to create a browser context")
	})
	_, resp, err := DialCDPForTest(t, url)
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Zero(t, managerHolds(f.m), "the hold ends before the answer")
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, s.State().GetStatus())
}

// A URL admits a client until the moment that it expires, and the next
// OpenCDPEndpoint forgets the URLs that expired.
func TestCdpProxyURLExpiresAtItsTTL(t *testing.T) {
	t.Parallel()
	clock := testutil.NewQuartzMock(t)
	clock.Set(time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC))
	ctx := testutil.DeadlineContext(t)
	f := newSessionFixture(t, clock)
	s := f.session("tab-ttl", "agent-tab")
	defer f.m.Hold("tab-ttl")()
	f.open(s)

	agent := Actor{AgentTabID: "agent-tab"}
	first, err := s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err)
	_, err = s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err, "a URL that no client uses")

	clock.Advance(cdpEndpointTTL - time.Millisecond).MustWait(ctx)
	client, _, err := DialCDPForTest(t, first.GetWsUrl())
	require.NoError(t, err, "a millisecond before it expires, the URL admits a client")
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)

	clock.Advance(time.Millisecond).MustWait(ctx)
	_, resp, err := DialCDPForTest(t, first.GetWsUrl())
	require.Error(t, err)
	require.NotNil(t, resp)
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "at its expiry, the URL admits no client")
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error, "a client that connected stays connected")

	second, err := s.OpenCDPEndpoint(t.Context(), agent)
	require.NoError(t, err)
	s.mu.Lock()
	tokens := len(s.cdp.tokens)
	s.mu.Unlock()
	assert.Equal(t, 1, tokens, "only the new URL is kept: the open forgot the unused URL that expired")
	again, _, err := DialCDPForTest(t, second.GetWsUrl())
	require.NoError(t, err)
	require.Nil(t, again.Call("", "Browser.getVersion", nil).Error)
}

// A closed endpoint starts again at the next OpenCDPEndpoint, on a new
// listener: the old URLs admit no client, and the new one does.
func TestCdpProxyEndpointStartsAgainAfterItsClose(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, oldURL := openCDPSession(t, f, "tab-restart")
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT)
	resp, err := s.OpenCDPEndpoint(t.Context(), Actor{AgentTabID: "agent-tab"})
	require.NoError(t, err)
	newURL := resp.GetWsUrl()
	assert.NotEqual(t, oldURL, newURL)
	client, _, err := DialCDPForTest(t, newURL)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)
	_, oldResp, err := DialCDPForTest(t, oldURL)
	require.Error(t, err, "the old URL admits no client")
	if oldResp != nil {
		assert.NotEqual(t, http.StatusSwitchingProtocols, oldResp.StatusCode)
	}
}

// Run the pump after the pipe ends but before the manager suspends the
// session. A reconnect in this interval would still get the dead browser.
func TestCdpProxyPumpLeavesCrashDisconnectToSession(t *testing.T) {
	t.Parallel()
	reader, writer := io.Pipe()
	conn := cdpconn.NewConn(reader, writer)
	client := &cdpClient{
		ctx:    t.Context(),
		events: conn.Subscribe(""),
		cancel: func() { t.Fatal("the pump disconnected the client before the session detached the browser") },
	}
	require.NoError(t, conn.Close())
	client.pump()
}

// A browser that crashes disconnects the client with the reason that asks it
// to connect again, and the endpoint stays for it.
func TestCdpProxyBrowserCrashDisconnectsTheClient(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-crash")
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	require.Nil(t, client.Call("", "Browser.getVersion", nil).Error)

	ctx, cancel := context.WithTimeout(t.Context(), cdpTestWait)
	defer cancel()
	_ = pageOf(t, s, "p1").proc.conn.Call(ctx, "", "Fake.crash", nil, nil)
	requireClosedWith(t, client, cdpReasonBrowserStopped)
	s.mu.Lock()
	detached := s.proc == nil
	s.mu.Unlock()
	require.True(t, detached, "a client that receives the close can reconnect immediately")
	require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "the client's end releases its hold")

	again, _, err := DialCDPForTest(t, url)
	require.NoError(t, err, "the endpoint stays")
	require.Nil(t, again.Call("", "Browser.getVersion", nil).Error, "the session opened again for the client")
}

// The user's taking control during a client's page operation fails that
// operation with the user's reason, before the client is disconnected.
func TestCdpProxyTakeOfControlCancelsAClientsPageOperation(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-cancel-create")
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	started := make(chan struct{}, 1)
	gate := make(chan struct{})
	t.Cleanup(sync.OnceFunc(func() { close(gate) }))
	f.server.hook("Target.createTarget", func(params json.RawMessage) (any, error) {
		started <- struct{}{}
		<-gate
		return f.server.defaultAnswer("Target.createTarget", params)
	})
	client.Send("", "Target.createTarget", map[string]any{"url": "about:blank"})
	select {
	case <-started:
	case <-time.After(cdpTestWait):
		t.Fatal("the client's createTarget never reached the browser")
	}

	s.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	requireClosedWith(t, client, cdpReasonUserTookControl)
	want := "raw CDP Target.createTarget: " + msgUserTookControl
	require.Eventually(t, func() bool { return slices.Contains(activityVerbs(t, s), want) }, cdpTestWait, 10*time.Millisecond, "the createTarget fails with the user's reason")
	assert.Len(t, s.State().GetPages(), 1, "no page opened")
}

// Chromium puts targets of its own into the session's browser context: the
// omnibox popup's WebUI at chrome://omnibox-popup.top-chrome/ (type
// browser_ui), and a component extension's service worker at
// chrome-extension://. A raw client attached to the WebUI runs script that has
// chrome.send, which reaches the browser beyond the tab (measured on Chrome
// for Testing 158), as a page's own script cannot. The proxy lists and
// attaches the page's own targets, such as its service worker, and never
// these.
func TestCdpProxyRefusesTheBrowsersOwnTargetsOfTheContext(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-browser-targets")
	ctxID := contextOf(s)
	extra := map[string]map[string]any{}
	for _, info := range []map[string]any{
		{"targetId": "omnibox-ui", "type": "browser_ui", "title": "Omnibox Popup", "url": "chrome://omnibox-popup.top-chrome/"},
		{"targetId": "extension-sw", "type": "service_worker", "title": "Service Worker", "url": "chrome-extension://glbjnfimcajjenihimblfaponejbkoph/background.js"},
		{"targetId": "page-sw", "type": "service_worker", "title": "Service Worker", "url": "http://localhost:5173/sw.js"},
	} {
		info["attached"] = false
		info["canAccessOpener"] = false
		info["browserContextId"] = ctxID
		extra[info["targetId"].(string)] = info
	}
	pageInfo := func(p *Page) map[string]any {
		return map[string]any{"targetId": string(p.targetID), "type": "page", "title": "", "url": "about:blank", "attached": true, "canAccessOpener": false, "browserContextId": ctxID}
	}
	f.server.hook("Target.getTargets", func(json.RawMessage) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		var infos []any
		for _, p := range s.readyPagesLocked() {
			infos = append(infos, pageInfo(p))
		}
		for _, id := range []string{"omnibox-ui", "extension-sw", "page-sw"} {
			infos = append(infos, extra[id])
		}
		return map[string]any{"targetInfos": infos}, nil
	})
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		if info, ok := extra[p.TargetID]; ok {
			return map[string]any{"targetInfo": info}, nil
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for _, page := range s.pages {
			if string(page.targetID) == p.TargetID {
				return map[string]any{"targetInfo": pageInfo(page)}, nil
			}
		}
		return nil, errors.New("No target with given id found")
	})
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)

	listed := client.Call("", "Target.getTargets", nil)
	require.Nil(t, listed.Error)
	assert.Contains(t, string(listed.Result), "page-sw", "the page's own service worker is listed")
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": "page-sw", "flatten": true})
	assert.Nil(t, attached.Error, "the page's own service worker is attached")

	attachesBefore := f.server.called("Target.attachToTarget")
	for _, id := range []string{"omnibox-ui", "extension-sw"} {
		assert.NotContains(t, string(listed.Result), id, "Target.getTargets lists the browser's own target %s", id)
		info := client.Call("", "Target.getTargetInfo", map[string]any{"targetId": id})
		assert.NotNil(t, info.Error, "Target.getTargetInfo answers for the browser's own target %s", id)
		refused := client.Call("", "Target.attachToTarget", map[string]any{"targetId": id, "flatten": true})
		assert.NotNil(t, refused.Error, "Target.attachToTarget attaches the client to the browser's own target %s", id)
	}
	assert.Equal(t, attachesBefore, f.server.called("Target.attachToTarget"), "no attach of the browser's own targets reaches the browser")

	require.Nil(t, client.Call("", "Target.setDiscoverTargets", map[string]any{"discover": true}).Error)
	discovered := eventTargetIDs(t, client, "Target.targetCreated")
	assert.Contains(t, discovered, "page-sw")
	assert.NotContains(t, discovered, "omnibox-ui", "discovery exposes the omnibox popup")
	assert.NotContains(t, discovered, "extension-sw", "discovery exposes the extension's service worker")

	root := attachClientToPage(t, client, s, "p1")
	for _, id := range []string{"omnibox-ui", "extension-sw"} {
		params := map[string]any{"targetInfo": extra[id]}
		f.server.emit("", "Target.targetCreated", params)
		f.server.emit("", "Target.targetInfoChanged", params)
	}
	f.server.emit("", "Target.targetCreated", targetInfoOf("another-page-worker", "worker", ctxID))
	f.server.emit(root, "Target.attachedToTarget", map[string]any{
		"sessionId": "extension-session", "targetInfo": extra["extension-sw"], "waitingForDebugger": true,
	})
	flushRelayedEvents(t, client, root)
	discovered = eventTargetIDs(t, client, "Target.targetCreated")
	assert.Contains(t, discovered, "another-page-worker")
	assert.NotContains(t, discovered, "omnibox-ui")
	assert.NotContains(t, discovered, "extension-sw")
	assert.Empty(t, eventTargetIDs(t, client, "Target.targetInfoChanged"))
	attachedEvents, _ := client.Events("Target.attachedToTarget")
	for _, event := range attachedEvents {
		assert.NotContains(t, string(event.Params), "extension-session")
	}
	assert.NotNil(t, client.Call("extension-session", "Runtime.enable", nil).Error)
}

type blockedCDPWriter struct {
	started chan struct{}
	release chan struct{}
	writes  atomic.Int32
}

func (w *blockedCDPWriter) Write(p []byte) (int, error) {
	if w.writes.Add(1) == 1 {
		close(w.started)
		<-w.release
	}
	return len(p), nil
}

func (*blockedCDPWriter) Close() error { return nil }

func TestCdpProxyDisconnectCancelsAForwardWaitingForThePipe(t *testing.T) {
	t.Parallel()
	ctx := testutil.DeadlineContext(t)
	writer := &blockedCDPWriter{started: make(chan struct{}), release: make(chan struct{})}
	reader, peer := io.Pipe()
	t.Cleanup(func() { _ = peer.Close() })
	proc := &browserProcess{conn: cdpconn.NewConn(reader, writer)}
	client := newCDPClient(&cdpEndpoint{}, Actor{}, nil, proc, "", func() {})
	t.Cleanup(client.events.Close)
	cdpCallDone := make(chan struct{})
	go func() {
		defer close(cdpCallDone)
		_, _ = proc.conn.Start("", "Browser.getVersion", nil)
	}()
	<-writer.started
	release := sync.OnceFunc(func() { close(writer.release) })
	t.Cleanup(release)
	forward := make(chan error, 1)
	go func() {
		forward <- client.forward(1, cdpIncoming{SessionID: "fake-page", Method: "Runtime.getIsolateId"})
	}()
	eventually(t, "the queued forward to acquire its response lock", func() bool {
		if client.callsMu.TryLock() {
			client.callsMu.Unlock()
			return false
		}
		return true
	})
	disconnected := make(chan struct{})
	go func() {
		client.disconnect("")
		close(disconnected)
	}()
	select {
	case <-disconnected:
	case <-ctx.Done():
		t.Error("disconnect waited for the client's queued write")
		release()
		<-disconnected
	}
	release()
	<-cdpCallDone
	assert.ErrorIs(t, <-forward, context.Canceled)
	assert.Equal(t, int32(1), writer.writes.Load())
}

func TestCdpProxySlowClientDisconnectsWithoutBreakingSharedBrowserConn(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-slow-client")
	fakeContextTargets(f, s)
	p1 := pageOf(t, s, "p1")

	// Connect a raw WebSocket client that stops reading, so its pump stalls.
	ctx, cancel := context.WithTimeout(t.Context(), cdpTestWait)
	defer cancel()
	ws, resp, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	t.Cleanup(func() { _ = ws.CloseNow() })

	// Attach the stalled client to p1 and subscribe to a flood of events.
	attachReq := `{"id":1,"method":"Target.attachToTarget","params":{"targetId":"` + string(p1.targetID) + `","flatten":true}}`
	require.NoError(t, ws.Write(ctx, websocket.MessageText, []byte(attachReq)))
	var attachedSession string
	for {
		_, raw, readErr := ws.Read(ctx)
		require.NoError(t, readErr)
		var respMsg struct {
			ID     int64 `json:"id"`
			Error  any   `json:"error"`
			Result struct {
				SessionID string `json:"sessionId"`
			} `json:"result"`
		}
		require.NoError(t, json.Unmarshal(raw, &respMsg), "raw=%s", string(raw))
		if respMsg.ID == 1 {
			require.Nil(t, respMsg.Error, "attach error raw=%s", string(raw))
			attachedSession = respMsg.Result.SessionID
			break
		}
	}
	require.NotEmpty(t, attachedSession)

	// Now never read from ws again while flooding large events on the attached
	// session (well above both cdpClientEventBuffer and proc.conn's queue).
	bigPayload := strings.Repeat("x", 16<<10)
	for i := range 6000 {
		f.server.emit(attachedSession, "Runtime.consoleAPICalled", map[string]any{
			"type": "log", "seq": i, "payload": bigPayload,
		})
	}

	// Only the stalled raw CDP client disconnects; the shared proc.conn and
	// session remain completely healthy.
	require.Eventually(t, func() bool { return managerHolds(f.m) == 0 }, cdpTestWait, 10*time.Millisecond, "stalled client must disconnect and release its hold")
	require.NoError(t, p1.proc.conn.Err(), "shared browser connection must survive a stalled raw CDP client")
	checkCtx, checkCancel := context.WithTimeout(t.Context(), cdpTestWait)
	defer checkCancel()
	require.NoError(t, p1.proc.conn.Call(checkCtx, "", "Browser.getVersion", nil, nil), "shared browser connection still answers CDP calls")
}

func TestCdpProxyAutoAttachReattachesAfterToggleAndDetach(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-auto-reattach")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)

	// Enable auto-attach: attaches p1 once.
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}).Error)
	attached1, _ := client.Events("Target.attachedToTarget")
	require.Len(t, attached1, 1)
	var ev1 struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached1[0].Params, &ev1))

	// Toggle auto-attach off and back on: must re-attach p1.
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": false, "waitForDebuggerOnStart": false}).Error)
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}).Error)
	attached2, _ := client.Events("Target.attachedToTarget")
	require.Len(t, attached2, 2, "toggling setAutoAttach off then on must re-attach still-living pages")

	// Detach the latest session via Target.detachFromTarget, then re-enable auto-attach: must re-attach again.
	var ev2 struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached2[1].Params, &ev2))
	require.Nil(t, client.Call("", "Target.detachFromTarget", map[string]any{"sessionId": ev2.SessionID}).Error)
	f.server.emit("", "Target.detachedFromTarget", map[string]any{"sessionId": ev2.SessionID})
	client.WaitEvent("Target.detachedFromTarget", func(m CDPTestMessage) bool {
		return strings.Contains(string(m.Params), ev2.SessionID)
	})
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}).Error)
	attached3, _ := client.Events("Target.attachedToTarget")
	assert.Len(t, attached3, 3, "detaching a session must clear attaching state so auto-attach can re-attach")
}

func TestCdpProxyAttachTargetDetachesOnCancelMidFlight(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-attach-cancel")
	fakeContextTargets(f, s)
	p1 := pageOf(t, s, "p1")

	attachStarted, releaseAttach := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseAttach) })
	defer release()
	f.server.hook("Target.attachToTarget", func(json.RawMessage) (any, error) {
		close(attachStarted)
		<-releaseAttach
		return map[string]any{"sessionId": "leaked-session"}, nil
	})
	client := newCDPClient(&cdpEndpoint{s: s}, Actor{}, nil, p1.proc, cdp.BrowserContextID(contextOf(s)), func() {})
	defer client.events.Close()
	defer client.cancel()
	defer client.writeCancel()
	_ = url

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, _, _, err := client.attachTarget(ctx, p1.targetID)
		done <- err
	}()
	testutil.Receive(t, attachStarted, "attachToTarget to reach fake server")
	cancel()
	require.ErrorIs(t, testutil.Receive(t, done, "attachTarget to cancel"), context.Canceled)
	release()

	eventually(t, "leaked session to be detached", func() bool {
		for _, call := range f.server.callLog("Target.detachFromTarget") {
			if strings.Contains(string(call.params), "leaked-session") {
				return true
			}
		}
		return false
	})
}

func TestCdpProxyRelayBrowserEventDoesNotBlockPumpOnAutoAttach(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-pump-nonblock")
	fakeContextTargets(f, s)
	ctxID := contextOf(s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")

	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true}).Error)

	attachStarted, releaseAttach := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseAttach) })
	defer release()
	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		if strings.Contains(string(params), "slow-page") {
			return targetInfoOf("slow-page", "page", ctxID), nil
		}
		return nil, errors.New("No target with given id found")
	})
	f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
		if strings.Contains(string(params), "slow-page") {
			close(attachStarted)
			<-releaseAttach
			return map[string]any{"sessionId": "slow-session"}, nil
		}
		return map[string]any{"sessionId": "other-session"}, nil
	})

	f.server.emit("", "Target.targetCreated", targetInfoOf("slow-page", "page", ctxID))
	testutil.Receive(t, attachStarted, "auto-attach of slow-page to start")

	// While auto-attach is blocked, pump() must still relay session events.
	f.server.emit(root, "Runtime.consoleAPICalled", map[string]any{"type": "log", "args": []any{}})
	got := make(chan struct{})
	go func() {
		client.WaitEvent("Runtime.consoleAPICalled", nil)
		close(got)
	}()
	select {
	case <-got:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("pump() was blocked by autoAttachTarget and stopped relaying events")
	}
	release()
}

func TestCdpProxyDetachSessionsHonorsTimeoutOnBlockedWrite(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		writer := &blockedCDPWriter{started: make(chan struct{}), release: make(chan struct{})}
		reader, peer := io.Pipe()
		defer func() { _ = peer.Close() }()
		conn := cdpconn.NewConn(reader, writer)
		defer func() { _ = conn.Close() }()
		proc := &browserProcess{conn: conn}
		client := newCDPClient(&cdpEndpoint{}, Actor{}, nil, proc, "", func() {})
		defer client.events.Close()
		defer client.cancel()
		defer client.writeCancel()
		client.registerSession("s-1", cdpClientSession{targetID: "t-1"})

		// Block the sole pipe writer goroutine on an earlier write.
		go func() { _, _ = conn.Start("", "Browser.getVersion", nil) }()
		<-writer.started
		defer close(writer.release)

		done := make(chan struct{})
		go func() {
			client.detachSessions()
			close(done)
		}()
		<-time.After(cdpDetachTimeout + time.Second)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("detachSessions hung past cdpDetachTimeout on blocked pipe write")
		}
	})
}

func TestCdpProxyWindowedInputKeepsGuardLiftedUntilResponse(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s, url := openCDPSession(t, f, "tab-cdp-input-lift")
	fakeContextTargets(f, s)
	p1 := pageOf(t, s, "p1")
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	root := attachClientToPage(t, client, s, "p1")

	inputStarted, releaseInput := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseInput) })
	defer release()
	f.server.hook("Input.dispatchMouseEvent", func(json.RawMessage) (any, error) {
		close(inputStarted)
		<-releaseInput
		return map[string]any{}, nil
	})

	id := client.Send(root, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": 10, "y": 10, "button": "left"})
	testutil.Receive(t, inputStarted, "dispatchMouseEvent to reach browser")

	// Send a local browser-level call to synchronize with readLoop after it
	// finished handling Input.dispatchMouseEvent. With the bug, readLoop is
	// stuck in withAgentInput's defer trying to re-enable the input guard while
	// Input.dispatchMouseEvent is still in flight (and p1.inputLifts is 0).
	localDone := make(chan struct{})
	go func() {
		defer close(localDone)
		resp := client.Call("", "Browser.setDownloadBehavior", map[string]any{})
		assert.Nil(t, resp.Error)
	}()
	select {
	case <-localDone:
	case <-time.After(2 * time.Second):
		release()
		t.Fatal("handleSessionMessage tried to re-enable input guard before forwarded input replied")
	}

	// While Input.dispatchMouseEvent is still in flight, p1's input guard MUST stay lifted!
	s.mu.Lock()
	ignoringWhileInFlight := p1.ignoringInput
	liftsWhileInFlight := p1.inputLifts
	s.mu.Unlock()
	assert.False(t, ignoringWhileInFlight, "input guard must remain lifted until browser replies to forwarded input")
	assert.Equal(t, 1, liftsWhileInFlight, "inputLifts must stay 1 until browser replies")

	release()
	ans, _ := client.Answer(id)
	require.Nil(t, ans.Error)
	eventually(t, "input guard restored after response", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return p1.ignoringInput && p1.inputLifts == 0
	})
}

func TestCdpProxyBrowserAttachedIframeGuardsInput(t *testing.T) {
	t.Parallel()
	f := newWindowFixture(t)
	s, url := openCDPSession(t, f, "tab-cdp-iframe-input")
	fakeContextTargets(f, s)
	p1 := pageOf(t, s, "p1")
	ctxID := contextOf(s)

	// Attach an OOPIF child to p1.
	f.server.emit(p1.sessionID, "Target.attachedToTarget", map[string]any{
		"sessionId": "oopif-page-sess",
		"targetInfo": map[string]any{
			"targetId": "oopif-target", "type": "iframe", "url": "https://frame.example/",
			"attached": true, "canAccessOpener": false, "browserContextId": ctxID,
		},
		"waitingForDebugger": false,
	})
	eventually(t, "iframe child registered on p1", func() bool {
		return len(ChildKindsForTest(s, "p1")) == 1
	})

	f.server.hook("Target.getTargetInfo", func(params json.RawMessage) (any, error) {
		if strings.Contains(string(params), "oopif-target") {
			return map[string]any{"targetInfo": map[string]any{
				"targetId": "oopif-target", "type": "iframe", "url": "https://frame.example/",
				"attached": true, "canAccessOpener": false, "browserContextId": ctxID,
			}}, nil
		}
		return nil, errors.New("No target with given id found")
	})

	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)
	attached := client.Call("", "Target.attachToTarget", map[string]any{"targetId": "oopif-target", "flatten": true})
	require.Nil(t, attached.Error)
	var res struct {
		SessionID string `json:"sessionId"`
	}
	require.NoError(t, json.Unmarshal(attached.Result, &res))

	inputStarted, releaseInput := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(releaseInput) })
	defer release()
	f.server.hook("Input.dispatchMouseEvent", func(json.RawMessage) (any, error) {
		close(inputStarted)
		<-releaseInput
		return map[string]any{}, nil
	})

	id := client.Send(res.SessionID, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": 5, "y": 5, "button": "left"})
	testutil.Receive(t, inputStarted, "iframe dispatchMouseEvent to reach browser")
	s.mu.Lock()
	ignoring := p1.ignoringInput
	s.mu.Unlock()
	assert.False(t, ignoring, "browser-level attached iframe input must lift owning page's input guard")
	release()
	ans, _ := client.Answer(id)
	require.Nil(t, ans.Error)
}

func TestCdpProxyEndpointCapsRetainedTokens(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-token-cap", "agent-tab")
	f.open(s)

	var firstURL, lastURL string
	for i := range maxCDPTokens + 10 {
		resp, err := s.OpenCDPEndpoint(t.Context(), Actor{AgentTabID: "agent-tab"})
		require.NoError(t, err)
		if i == 0 {
			firstURL = resp.GetWsUrl()
		}
		lastURL = resp.GetWsUrl()
	}
	s.mu.Lock()
	tokenCount := len(s.cdp.tokens)
	s.mu.Unlock()
	assert.LessOrEqual(t, tokenCount, maxCDPTokens, "endpoint must cap retained tokens")
	// Latest token connects; evicted earliest token is rejected.
	_, resp, err := DialCDPForTest(t, firstURL)
	require.Error(t, err)
	if resp != nil {
		assert.Equal(t, http.StatusNotFound, resp.StatusCode)
	}
	client, _, err := DialCDPForTest(t, lastURL)
	require.NoError(t, err)
	client.Close()
}

func TestCdpProxySetAutoAttachSkipsRedundantGetTargetInfo(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s, url := openCDPSession(t, f, "tab-no-redundant-info")
	fakeContextTargets(f, s)
	client, _, err := DialCDPForTest(t, url)
	require.NoError(t, err)

	infoBefore := f.server.called("Target.getTargetInfo")
	require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}).Error)
	assert.Equal(t, infoBefore, f.server.called("Target.getTargetInfo"), "setAutoAttach already has TargetInfo from Target.getTargets")
}

func TestCdpProxySetAutoAttachOffCancelsStaleAndInFlightAutoAttach(t *testing.T) {
	t.Parallel()

	t.Run("autoAttachTarget and tryBeginAutoAttach do not attach when autoAttach is off", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s, _ := openCDPSession(t, f, "tab-auto-off-stale")
		fakeContextTargets(f, s)
		p1 := pageOf(t, s, "p1")
		ctxID := contextOf(s)
		client := newCDPClient(&cdpEndpoint{s: s}, Actor{}, nil, p1.proc, cdp.BrowserContextID(ctxID), func() {})
		defer client.events.Close()
		defer client.cancel()
		defer client.writeCancel()

		f.server.hook("Target.attachToTarget", func(json.RawMessage) (any, error) {
			return nil, errors.New("unexpected attach while autoAttach is off")
		})
		attachesBefore := f.server.called("Target.attachToTarget")
		rawInfo, err := json.Marshal(target.Info{
			TargetID:         "later-page",
			Type:             "page",
			URL:              "https://example.com",
			BrowserContextID: cdp.BrowserContextID(ctxID),
		})
		require.NoError(t, err)
		_, _, _, ok := client.tryBeginAutoAttach("later-page")
		assert.False(t, ok, "tryBeginAutoAttach must refuse when autoAttach is off")
		client.autoAttachTarget("later-page", &contextTargetInfo{
			info: target.Info{TargetID: "later-page", Type: "page", URL: "https://example.com", BrowserContextID: cdp.BrowserContextID(ctxID)},
			raw:  rawInfo,
		})
		assert.Equal(t, attachesBefore, f.server.called("Target.attachToTarget"), "autoAttachTarget must not attach once autoAttach is off")
		client.mu.Lock()
		assert.Empty(t, client.attaching, "refused autoAttachTarget must not leave an attaching entry")
		client.mu.Unlock()
	})

	t.Run("tryBeginAutoAttach claims a target once per enabled epoch", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s, _ := openCDPSession(t, f, "tab-try-begin-once")
		fakeContextTargets(f, s)
		p1 := pageOf(t, s, "p1")
		ctxID := contextOf(s)
		client := newCDPClient(&cdpEndpoint{s: s}, Actor{}, nil, p1.proc, cdp.BrowserContextID(ctxID), func() {})
		defer client.events.Close()
		defer client.cancel()
		defer client.writeCancel()

		client.mu.Lock()
		client.autoAttach = true
		client.autoAttachGen = 1
		client.autoAttachCtx, client.autoAttachCancel = context.WithCancel(client.ctx)
		client.mu.Unlock()

		done1, ctx1, gen1, ok1 := client.tryBeginAutoAttach("later-page")
		require.True(t, ok1)
		require.NotNil(t, done1)
		require.NotNil(t, ctx1)
		assert.Equal(t, uint64(1), gen1)
		close(done1)

		_, _, _, ok2 := client.tryBeginAutoAttach("later-page")
		assert.False(t, ok2, "duplicate targetCreated in the same epoch must not start a second attach")
	})

	t.Run("stale finishAutoAttach detaches its session without clearing a newer generation claim", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s, _ := openCDPSession(t, f, "tab-auto-stale-gen")
		fakeContextTargets(f, s)
		p1 := pageOf(t, s, "p1")
		ctxID := contextOf(s)
		client := newCDPClient(&cdpEndpoint{s: s}, Actor{}, nil, p1.proc, cdp.BrowserContextID(ctxID), func() {})
		defer client.events.Close()
		defer client.cancel()
		defer client.writeCancel()

		f.server.hook("Target.attachToTarget", func(json.RawMessage) (any, error) {
			return map[string]any{"sessionId": "stale-gen-session"}, nil
		})
		rawInfo, err := json.Marshal(target.Info{
			TargetID:         "later-page",
			Type:             "page",
			URL:              "https://example.com",
			BrowserContextID: cdp.BrowserContextID(ctxID),
		})
		require.NoError(t, err)
		staleDone := make(chan struct{})
		newerDone := make(chan struct{})
		client.mu.Lock()
		client.autoAttach = true
		client.autoAttachGen = 2
		client.autoAttachCtx, client.autoAttachCancel = context.WithCancel(client.ctx)
		client.attaching["later-page"] = newerDone
		client.mu.Unlock()

		// Run finishAutoAttach with generation 1 (stale) while generation 2 owns attaching["later-page"].
		client.finishAutoAttach(client.ctx, 1, "later-page", &contextTargetInfo{
			info: target.Info{TargetID: "later-page", Type: "page", URL: "https://example.com", BrowserContextID: cdp.BrowserContextID(ctxID)},
			raw:  rawInfo,
		}, staleDone)
		<-staleDone

		client.mu.Lock()
		_, stillRegistered := client.sessions["stale-gen-session"]
		keptNewer := client.attaching["later-page"] == newerDone
		client.mu.Unlock()
		assert.False(t, stillRegistered, "stale session must be removed from client sessions")
		assert.True(t, keptNewer, "stale cleanup must not delete a newer generation's attaching claim")
		eventually(t, "stale generation session to be detached", func() bool {
			for _, call := range f.server.callLog("Target.detachFromTarget") {
				if strings.Contains(string(call.params), "stale-gen-session") {
					return true
				}
			}
			return false
		})
	})

	t.Run("turning autoAttach off cancels an in-flight attach and detaches its late session", func(t *testing.T) {
		t.Parallel()
		f := newSessionFixture(t, nil)
		s, url := openCDPSession(t, f, "tab-auto-off-inflight")
		fakeContextTargets(f, s)
		ctxID := contextOf(s)
		client, _, err := DialCDPForTest(t, url)
		require.NoError(t, err)
		root := attachClientToPage(t, client, s, "p1")

		require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": true, "flatten": true}).Error)

		attachStarted, releaseAttach := make(chan struct{}), make(chan struct{})
		release := sync.OnceFunc(func() { close(releaseAttach) })
		defer release()
		f.server.hook("Target.attachToTarget", func(params json.RawMessage) (any, error) {
			if strings.Contains(string(params), "slow-page") {
				close(attachStarted)
				<-releaseAttach
				return map[string]any{"sessionId": "stale-auto-session"}, nil
			}
			return map[string]any{"sessionId": "other-session"}, nil
		})

		f.server.emit("", "Target.targetCreated", targetInfoOf("slow-page", "page", ctxID))
		testutil.Receive(t, attachStarted, "auto-attach of slow-page to start")

		require.Nil(t, client.Call("", "Target.setAutoAttach", map[string]any{"autoAttach": false}).Error)
		release()

		eventually(t, "stale auto-attached session to be detached", func() bool {
			for _, call := range f.server.callLog("Target.detachFromTarget") {
				if strings.Contains(string(call.params), "stale-auto-session") {
					return true
				}
			}
			return false
		})
		flushRelayedEvents(t, client, root)
		attached, _ := client.Events("Target.attachedToTarget")
		for _, ev := range attached {
			assert.NotContains(t, string(ev.Params), "stale-auto-session", "canceled auto-attach must not emit Target.attachedToTarget")
		}
	})
}

func TestCdpPageTargetURLAllowlist(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		url     string
		offline bool
		want    bool
	}{
		{name: "empty new target", url: "", want: true},
		{name: "http url", url: "http://example.com/a", want: true},
		{name: "https uppercase", url: "HTTPS://EXAMPLE.COM/a", want: true},
		{name: "about blank", url: "about:blank", want: true},
		{name: "about blank uppercase", url: "ABOUT:BLANK", want: true},
		{name: "about blank fragment", url: "about:blank#section", want: true},
		{name: "about blank query", url: "about:blank?from=test", want: true},
		{name: "about srcdoc", url: "about:srcdoc", want: true},
		{name: "about srcdoc uppercase fragment", url: "ABOUT:SRCDOC#top", want: true},
		{name: "about settings refused", url: "about:settings", want: false},
		{name: "about double slash refused", url: "about://blank", want: false},
		{name: "data url", url: "data:text/html,<h1>hi</h1>", want: true},
		{name: "data url uppercase with raw percent", url: "DATA:text/html,<div style='width:100%'>", want: true},
		{name: "blob opaque origin", url: "blob:null/550e8400-e29b-41d4-a716-446655440000", want: true},
		{name: "blob opaque uppercase", url: "BLOB:NULL/uuid", want: true},
		{name: "blob https", url: "blob:https://example.com/uuid", want: true},
		{name: "blob https uppercase", url: "BLOB:HTTPS://example.com/uuid", want: true},
		{name: "blob offline doc refused in online mode", url: "blob:http://tab.doc.leapmux.internal/uuid", offline: false, want: false},
		{name: "blob offline doc allowed in offline mode", url: "blob:http://tab.doc.leapmux.internal/uuid", offline: true, want: true},
		{name: "blob chrome refused", url: "blob:chrome://settings/uuid", want: false},
		{name: "blob nested blob refused", url: "blob:blob:https://example.com/uuid", want: false},
		{name: "blob about blank refused", url: "blob:about:blank", want: false},
		{name: "filesystem https", url: "filesystem:https://example.com/temporary/doc.html", want: true},
		{name: "filesystem http uppercase", url: "FILESYSTEM:HTTP://localhost:3000/persistent/a.js", want: true},
		{name: "filesystem offline doc refused online", url: "filesystem:http://tab.doc.leapmux.internal/temporary/a.html", offline: false, want: false},
		{name: "filesystem offline doc allowed offline", url: "filesystem:http://tab.doc.leapmux.internal/temporary/a.html", offline: true, want: true},
		{name: "filesystem chrome refused", url: "filesystem:chrome://settings/temporary/a.html", want: false},
		{name: "filesystem opaque null refused", url: "filesystem:null/temporary/a.html", want: false},
		{name: "chrome settings refused", url: "chrome://settings", want: false},
		{name: "extension refused", url: "chrome-extension://abcdef/bg.html", want: false},
		{name: "file url refused", url: "file:///etc/passwd", want: false},
		{name: "javascript url refused", url: "javascript:alert(1)", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			info := &target.Info{TargetID: "t-1", Type: "page", URL: tc.url}
			assert.Equal(t, tc.want, cdpPageTarget(info, tc.offline))
		})
	}
}
