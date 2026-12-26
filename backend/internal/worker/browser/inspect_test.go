package browser

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

func TestLimitOfAppliesTheDefaultAndTheRange(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		limit int32
		want  int
	}{
		{0, 20},
		{1, 1},
		{100, 100},
	} {
		got, err := limitOf(tc.limit, 20, 100, "the limit")
		require.NoError(t, err, "limit %d", tc.limit)
		assert.Equal(t, tc.want, got, "limit %d", tc.limit)
	}
	for _, limit := range []int32{-1, 101, 1 << 30} {
		_, err := limitOf(limit, 20, 100, "the limit")
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "limit %d", limit)
		assert.Equal(t, "the limit must be between 1 and 100", argErr.Error())
	}
}

func TestConsoleSeverityOrdersTheLevels(t *testing.T) {
	t.Parallel()
	order := []leapmuxv1.BrowserConsoleLevel{
		leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED,
		leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG,
		leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO,
		leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING,
		leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR,
	}
	for i := 1; i < len(order); i++ {
		assert.Less(t, consoleSeverity(order[i-1]), consoleSeverity(order[i]), "%s is less severe than %s", order[i-1], order[i])
	}
}

// A minimum level keeps the entries at it and above; no minimum keeps every
// entry, debug included.
func TestSessionConsoleKeepsTheEntriesAtOrAboveTheMinimumLevel(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-console-levels", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	for _, call := range []struct{ kind, text string }{{"debug", "trace me"}, {"info", "fyi"}, {"warning", "careful"}, {"assert", "Assertion failed"}} {
		f.server.emit(p1.sessionID, "Runtime.consoleAPICalled", map[string]any{"type": call.kind, "args": []any{map[string]any{"type": "string", "value": call.text}}, "executionContextId": 1, "timestamp": 1})
	}
	eventually(t, "four entries", func() bool {
		res, _, err := s.Console(t.Context(), "", "probe", &leapmuxv1.BrowserConsoleQuery{IncludeRead: true})
		return err == nil && len(res.GetEntries()) == 4
	})
	texts := func(min leapmuxv1.BrowserConsoleLevel) []string {
		t.Helper()
		res, _, err := s.Console(t.Context(), "", UserCaller, &leapmuxv1.BrowserConsoleQuery{IncludeRead: true, MinLevel: min})
		require.NoError(t, err)
		var out []string
		for _, e := range res.GetEntries() {
			out = append(out, e.GetText())
		}
		return out
	}
	all := []string{"trace me", "fyi", "careful", "Assertion failed"}
	assert.Equal(t, all, texts(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_UNSPECIFIED))
	assert.Equal(t, all, texts(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG))
	assert.Equal(t, all[1:], texts(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO))
	assert.Equal(t, []string{"Assertion failed"}, texts(leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR), "console.assert is an error")
}

// A request fails by a network error or by an HTTP status of 400 or more; a
// status of 399 is no failure.
func TestSessionNetworkListCountsAStatusOf400OrMoreAsAFailure(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-net-failed", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	respond := func(id string, status int) {
		f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent(id, "https://example.com/api/"+id, map[string]any{}))
		f.server.emit(p1.sessionID, "Network.responseReceived", map[string]any{"requestId": id, "loaderId": "loader-1", "timestamp": 10.5, "type": "Fetch", "hasExtraInfo": false, "response": httpResponseOf("https://example.com/api/"+id, status)})
	}
	respond("s200", 200)
	respond("s399", 399)
	respond("s400", 400)
	respond("s503", 503)
	f.server.emit(p1.sessionID, "Network.requestWillBeSent", requestEvent("dns", "https://missing.test/dns", map[string]any{}))
	f.server.emit(p1.sessionID, "Network.loadingFailed", map[string]any{"requestId": "dns", "timestamp": 11.0, "type": "Fetch", "errorText": "net::ERR_NAME_NOT_RESOLVED", "canceled": false})
	flushPageEvents(t, f, p1)

	ids := func(q *leapmuxv1.BrowserNetworkListQuery) []string {
		t.Helper()
		q.IncludeRead = true
		res, _, err := s.NetworkList(t.Context(), "", UserCaller, q)
		require.NoError(t, err)
		var out []string
		for _, e := range res.GetEntries() {
			out = append(out, e.GetRequestId())
		}
		return out
	}
	assert.Equal(t, []string{"s400", "s503", "dns"}, ids(&leapmuxv1.BrowserNetworkListQuery{FailedOnly: true}))
	assert.Equal(t, []string{"s400", "s503"}, ids(&leapmuxv1.BrowserNetworkListQuery{FailedOnly: true, UrlContains: "/api/"}), "both filters apply")
	assert.Equal(t, []string{"s200", "s399", "s400", "s503"}, ids(&leapmuxv1.BrowserNetworkListQuery{UrlContains: "example.com"}))

	for _, limit := range []int32{-1, maxNetworkLimit + 1} {
		_, _, err := s.NetworkList(t.Context(), "", UserCaller, &leapmuxv1.BrowserNetworkListQuery{Limit: limit})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, "limit %d", limit)
	}
	_, _, err := s.NetworkList(t.Context(), "p9", UserCaller, &leapmuxv1.BrowserNetworkListQuery{})
	var notFound *NotFoundError
	require.ErrorAs(t, err, &notFound)
}

// A request of an out-of-process iframe is read on the iframe's own session:
// its request body when it has one, and its response body only after it
// finished.
func TestSessionNetworkGetReadsTheBodiesOnTheSessionThatSawTheRequest(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	var mu sync.Mutex
	failPostData := false
	f.server.hook("Network.getRequestPostData", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		if failPostData {
			return nil, errors.New("No post data available for the request")
		}
		return map[string]any{"postData": base64.StdEncoding.EncodeToString([]byte("name=ada&role=admin")), "base64Encoded": true}, nil
	})
	f.server.hook("Network.getResponseBody", func(json.RawMessage) (any, error) {
		return map[string]any{"body": "ok", "base64Encoded": false}, nil
	})
	s := f.session("tab-net-bodies", "")
	f.open(s)
	p1 := pageOf(t, s, "p1")
	f.server.emit(p1.sessionID, "Target.attachedToTarget", attachChildEvent(s, "frame-child", "iframe", false))
	eventually(t, "the frame", func() bool { return len(ChildKindsForTest(s, "p1")) == 1 })
	post := requestEvent("post-1", "https://pay.test/submit", map[string]any{"Content-Type": "application/x-www-form-urlencoded"})
	post["request"].(map[string]any)["method"] = "POST"
	post["request"].(map[string]any)["hasPostData"] = true
	f.server.emit("frame-child", "Network.requestWillBeSent", post)
	get := func(q *leapmuxv1.BrowserNetworkGetQuery) *leapmuxv1.BrowserNetworkGetResult {
		t.Helper()
		var got *leapmuxv1.BrowserNetworkGetResult
		eventually(t, "the request", func() bool {
			res, _, err := s.NetworkGet(t.Context(), "p1", q)
			got = res
			return err == nil
		})
		return got
	}
	bodyCalls := func() []fakeCall { return f.server.callLog("Network.getRequestPostData", "Network.getResponseBody") }

	plain := get(&leapmuxv1.BrowserNetworkGetQuery{RequestId: "post-1"})
	assert.Equal(t, "POST", plain.GetEntry().GetMethod())
	assert.Empty(t, plain.GetRequestBody())
	assert.Empty(t, bodyCalls(), "without include_bodies nothing reads a body")

	pending := get(&leapmuxv1.BrowserNetworkGetQuery{RequestId: "post-1", IncludeBodies: true, MaxBodyBytes: 8})
	assert.Equal(t, []byte("name=ada"), pending.GetRequestBody())
	assert.True(t, pending.GetBodyTruncated())
	assert.Empty(t, pending.GetResponseBody())
	calls := bodyCalls()
	require.Len(t, calls, 1, "an unfinished request has no response body to read")
	assert.Equal(t, "Network.getRequestPostData", calls[0].method)
	assert.Equal(t, "frame-child", calls[0].sessionID, "the frame's session holds the request")

	f.server.emit("frame-child", "Network.loadingFinished", map[string]any{"requestId": "post-1", "timestamp": 10.5, "encodedDataLength": 2})
	eventually(t, "the request to finish", func() bool {
		res, _, err := s.NetworkList(t.Context(), "p1", "finish-probe", &leapmuxv1.BrowserNetworkListQuery{IncludeRead: true})
		return err == nil && len(res.GetEntries()) == 1 && res.GetEntries()[0].GetDurationMs() == 500
	})
	mu.Lock()
	failPostData = true
	mu.Unlock()
	done := get(&leapmuxv1.BrowserNetworkGetQuery{RequestId: "post-1", IncludeBodies: true})
	assert.Empty(t, done.GetRequestBody(), "a request body that cannot be read is left out")
	assert.Equal(t, []byte("ok"), done.GetResponseBody())
	assert.False(t, done.GetBodyTruncated())
	for _, call := range bodyCalls() {
		assert.Equal(t, "frame-child", call.sessionID, "%s", call.method)
	}
}

func TestCapBodyKeepsABodyOfExactlyTheLimit(t *testing.T) {
	t.Parallel()
	body, truncated := capBody([]byte("1234"), 4, false)
	assert.Equal(t, []byte("1234"), body)
	assert.False(t, truncated)
	body, truncated = capBody([]byte("12345"), 4, false)
	assert.Equal(t, []byte("1234"), body)
	assert.True(t, truncated)
	body, truncated = capBody(nil, 4, true)
	assert.Empty(t, body)
	assert.True(t, truncated, "a body that fits keeps the cut of an earlier body")
}

func TestHeaderListRedactsTheSecretHeadersInAnyCase(t *testing.T) {
	t.Parallel()
	headers := map[string]string{
		"AUTHORIZATION":       "Bearer t",
		"Proxy-Authorization": "Basic x",
		"set-cookie":          "sid=1",
		"X-Api-Key":           "visible",
		"Accept":              "*/*",
	}
	assert.Equal(t, []*leapmuxv1.BrowserHeader{
		{Name: "AUTHORIZATION", Value: redactedValue},
		{Name: "Accept", Value: "*/*"},
		{Name: "Proxy-Authorization", Value: redactedValue},
		{Name: "X-Api-Key", Value: "visible"},
		{Name: "set-cookie", Value: redactedValue},
	}, headerList(headers))
	assert.Empty(t, headerList(nil))
}

// The fake answers the element reads of Read: every ref resolves, and each
// read returns outcome.
func answerReads(f *sessionFixture, outcome func(field, attribute string, allowPassword bool) map[string]any) (args func() []readCallArg) {
	var mu sync.Mutex
	var seen []readCallArg
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-read"}}, nil
	})
	f.server.hook("Runtime.callFunctionOn", func(params json.RawMessage) (any, error) {
		var p struct {
			FunctionDeclaration string `json:"functionDeclaration"`
			Arguments           []struct {
				Value json.RawMessage `json:"value"`
			} `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(p.FunctionDeclaration, "function(field, attribute, allowPassword)") || len(p.Arguments) != 3 {
			return nil, errors.New("not a read")
		}
		var field, attribute string
		var allowPassword bool
		_ = json.Unmarshal(p.Arguments[0].Value, &field)
		_ = json.Unmarshal(p.Arguments[1].Value, &attribute)
		_ = json.Unmarshal(p.Arguments[2].Value, &allowPassword)
		mu.Lock()
		seen = append(seen, readCallArg{field: field, attribute: attribute, allowPassword: allowPassword})
		mu.Unlock()
		return map[string]any{"result": map[string]any{"type": "object", "value": outcome(field, attribute, allowPassword)}}, nil
	})
	return func() []readCallArg {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(seen)
	}
}

type readCallArg struct {
	field         string
	attribute     string
	allowPassword bool
}

// Read refuses a query that it cannot run before it opens the session.
func TestReadRefusesAnIncompleteQueryBeforeItOpens(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-args", "")
	for name, q := range map[string]*leapmuxv1.BrowserReadQuery{
		"no field":                  {Ref: "e1"},
		"an attribute with no name": {Ref: "e1", Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE},
		"a text with no ref":        {Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT},
		"a box with no ref":         {Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX},
	} {
		_, _, err := s.Read(t.Context(), "", q, Actor{AgentTabID: "agent-1"})
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr, name)
	}
	assert.Zero(t, f.server.called("Target.createBrowserContext"), "no refused read opened the session")
}

func TestReadAsksTheElementForTheFieldByName(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-fields", "")
	f.open(s)
	args := answerReads(f, func(field, attribute string, _ bool) map[string]any {
		switch {
		case field == "attribute" && attribute == "data-state":
			return map[string]any{"value": "", "present": false}
		case field == "checked":
			return map[string]any{"value": "true", "present": true}
		default:
			return map[string]any{"value": "Hello", "present": true}
		}
	})
	ref := assignRef(t, s, "button", "Hello", 31)
	read := func(field leapmuxv1.BrowserReadField, attribute string) *leapmuxv1.BrowserReadResult {
		t.Helper()
		res, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: field, Attribute: attribute}, Actor{AgentTabID: "agent-1"})
		require.NoError(t, err, "%s", field)
		return res
	}
	text := read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT, "")
	assert.Equal(t, "Hello", text.GetValue())
	assert.True(t, text.GetPresent())
	absent := read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE, "data-state")
	assert.False(t, absent.GetPresent(), "an absent attribute reads as absent")
	assert.Equal(t, "true", read(leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED, "").GetValue())
	assert.Equal(t, []readCallArg{
		{field: "text", attribute: "", allowPassword: false},
		{field: "attribute", attribute: "data-state", allowPassword: false},
		{field: "checked", attribute: "", allowPassword: false},
	}, args(), "the field goes to the element in lowercase")
}

func TestReadRefusesAPasswordFieldForAnAgentAndAllowsTheUser(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-password", "")
	f.open(s)
	args := answerReads(f, func(field, _ string, allowPassword bool) map[string]any {
		if field == "value" && !allowPassword {
			return map[string]any{"error": "password"}
		}
		return map[string]any{"value": "hunter2", "present": true}
	})
	ref := assignRef(t, s, "textbox", "Password", 32)
	q := &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE}

	_, _, err := s.Read(t.Context(), "", q, Actor{AgentTabID: "agent-1"})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, "password")

	res, _, err := s.Read(t.Context(), "", q, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "hunter2", res.GetValue())
	assert.Equal(t, []readCallArg{
		{field: "value", attribute: "", allowPassword: false},
		{field: "value", attribute: "", allowPassword: true},
	}, args())
}

func TestReadReportsAnElementWithoutAValueAndAFieldThatItCannotRead(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-errors", "")
	f.open(s)
	answerReads(f, func(field, _ string, _ bool) map[string]any {
		if field == "value" {
			return map[string]any{"error": "no-value"}
		}
		return map[string]any{"error": "field"}
	})
	ref := assignRef(t, s, "link", "Docs", 33)
	_, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE}, Actor{AgentTabID: "agent-1"})
	var actionErr *ActionError
	require.ErrorAs(t, err, &actionErr)
	assert.Contains(t, actionErr.Message, "has no value; read its text instead")
	_, _, err = s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE}, Actor{AgentTabID: "agent-1"})
	var argErr *ArgumentError
	require.ErrorAs(t, err, &argErr)
	assert.Contains(t, argErr.Message, "BROWSER_READ_FIELD_VISIBLE cannot be read")

	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) { return nil, errors.New("No node with given id found") })
	_, _, err = s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT}, Actor{AgentTabID: "agent-1"})
	require.ErrorIs(t, err, ErrStaleRef, "a node that is gone makes the ref stale")
}

// The selection is read in LeapMux's world of the main frame, which the read
// creates when the page has none, so no script of the page sees the read.
func TestReadSelectionEvaluatesInLeapMuxsWorld(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-selection", "")
	f.open(s)
	f.server.hook("Page.createIsolatedWorld", func(json.RawMessage) (any, error) {
		return map[string]any{"executionContextId": 77}, nil
	})
	f.server.hook("Runtime.evaluate", func(json.RawMessage) (any, error) {
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"value": "chosen words", "present": true}}}, nil
	})
	res, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION}, Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	assert.Equal(t, "chosen words", res.GetValue())
	assert.True(t, res.GetPresent())

	worlds := f.server.callLog("Page.createIsolatedWorld")
	require.Len(t, worlds, 1)
	var world struct {
		FrameID   string `json:"frameId"`
		WorldName string `json:"worldName"`
	}
	require.NoError(t, json.Unmarshal(worlds[0].params, &world))
	assert.Equal(t, "frame-1", world.FrameID, "the world is the main frame's")
	assert.Equal(t, isolatedWorldName, world.WorldName)
	evals := f.server.callLog("Runtime.evaluate")
	require.Len(t, evals, 1)
	var eval struct {
		Expression string `json:"expression"`
		ContextID  int    `json:"contextId"`
	}
	require.NoError(t, json.Unmarshal(evals[0].params, &eval))
	assert.Equal(t, readSelectionExpr(false), eval.Expression)
	assert.Equal(t, 77, eval.ContextID)
}

func TestReadRefusesPasswordTextAndSelectionForAgent(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-password-text-sel", "")
	f.open(s)
	// Selection read refuses password selection for agent and passes allowPassword=true for user.
	f.server.hook("Page.createIsolatedWorld", func(json.RawMessage) (any, error) {
		return map[string]any{"executionContextId": 88}, nil
	})
	f.server.hook("Runtime.evaluate", func(raw json.RawMessage) (any, error) {
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(raw, &p)
		if strings.HasSuffix(p.Expression, "(false)") {
			return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"error": "password"}}}, nil
		}
		return map[string]any{"result": map[string]any{"type": "object", "value": map[string]any{"value": "secret-sel", "present": true}}}, nil
	})
	_, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION}, Actor{AgentTabID: "agent-1"})
	var refused *RefusedError
	require.ErrorAs(t, err, &refused)
	assert.Contains(t, refused.Message, "password")

	res, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION}, Actor{User: true})
	require.NoError(t, err)
	assert.Equal(t, "secret-sel", res.GetValue())

	// Verify readFn and pickInfoFn embed centralized password text/selection protection.
	assert.Contains(t, readFn, "field === 'text'")
	assert.Contains(t, readFn, "redactPasswordSubtree")
	assert.Contains(t, pickInfoFn, "stripPasswordNode")
	assert.Contains(t, pickInfoFn, "redactPasswordSubtree")

	// Password subtree helpers must avoid full querySelectorAll('*') scans and
	// pierce open shadow roots across readFn, pickInfoFn, and readSelectionExpr.
	assert.NotContains(t, passwordFieldJS, `querySelectorAll('*')`)
	assert.NotContains(t, readFn, `querySelectorAll('*')`)
	assert.NotContains(t, readSelectionExpr(false), `querySelectorAll('*')`)
	assert.Contains(t, passwordFieldJS, `input[type="password" i], [autocomplete]`)
	assert.Contains(t, passwordFieldJS, "shadowRoot")
	assert.Contains(t, readFn, "hasPasswordSubtree")
	assert.Contains(t, pickInfoFn, "hasPasswordSubtree")
}

// The box of an element is the bounding box of its content quads; an element
// with no quads has no box.
func TestReadBoxOfAnElement(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-box", "")
	f.open(s)
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-box"}}, nil
	})
	var mu sync.Mutex
	quads := []any{[]any{10, 20, 110, 20, 110, 70, 10, 70}, []any{10, 70, 60, 70, 60, 90, 10, 90}}
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		mu.Lock()
		defer mu.Unlock()
		return map[string]any{"quads": quads}, nil
	})
	ref := assignRef(t, s, "img", "Logo", 34)
	query := &leapmuxv1.BrowserReadQuery{Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX}
	res, _, err := s.Read(t.Context(), "", query, Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	assert.True(t, res.GetPresent())
	assert.Equal(t, &leapmuxv1.BrowserRect{X: 10, Y: 20, Width: 100, Height: 70}, res.GetBox(), "the box holds every quad")

	mu.Lock()
	quads = []any{}
	mu.Unlock()
	res, _, err = s.Read(t.Context(), "", query, Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	assert.False(t, res.GetPresent(), "an element with no quads has no box")
	assert.Nil(t, res.GetBox())
}

func TestReadBoxPreservesAProtocolFailure(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-box-error", "")
	f.open(s)
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-box"}}, nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		return nil, errors.New("geometry transport failed")
	})
	ref := assignRef(t, s, "img", "Logo", 34)
	_, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{
		Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX,
	}, Actor{AgentTabID: "agent-1"})
	require.ErrorContains(t, err, "geometry transport failed")
}

func TestReadBoxOfUnrenderedElementReturnsAbsent(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-read-box-unrendered", "")
	f.open(s)
	f.server.hook("DOM.resolveNode", func(json.RawMessage) (any, error) {
		return map[string]any{"object": map[string]any{"type": "object", "objectId": "obj-box"}}, nil
	})
	f.server.hook("DOM.getContentQuads", func(json.RawMessage) (any, error) {
		return nil, errors.New("Could not compute content quads.")
	})
	ref := assignRef(t, s, "div", "Hidden", 35)
	res, _, err := s.Read(t.Context(), "", &leapmuxv1.BrowserReadQuery{
		Ref: ref, Field: leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX,
	}, Actor{AgentTabID: "agent-1"})
	require.NoError(t, err)
	assert.False(t, res.GetPresent())
	assert.Nil(t, res.GetBox())
}

func TestSessionNetworkGetPropagatesContextCancellationOnBodies(t *testing.T) {
	t.Parallel()
	for _, failAt := range []string{"post", "response"} {
		t.Run(failAt, func(t *testing.T) {
			t.Parallel()
			f := newSessionFixture(t, nil)
			callCtx, cancel := context.WithCancel(t.Context())
			defer cancel()
			// The browser answers only after the call returned. An earlier answer
			// arrives together with the cancellation, and the call can take either.
			returned := make(chan struct{})
			f.server.hook("Network.getRequestPostData", func(json.RawMessage) (any, error) {
				if failAt == "post" {
					cancel()
					<-returned
					return nil, callCtx.Err()
				}
				return map[string]any{"postData": "ok", "base64Encoded": false}, nil
			})
			f.server.hook("Network.getResponseBody", func(json.RawMessage) (any, error) {
				if failAt == "response" {
					cancel()
					<-returned
					return nil, callCtx.Err()
				}
				return map[string]any{"body": "ok", "base64Encoded": false}, nil
			})
			s := f.session("tab-net-cancel-"+failAt, "")
			f.open(s)
			p1 := pageOf(t, s, "p1")
			post := requestEvent("req-1", "https://example.test/api", map[string]any{})
			post["request"].(map[string]any)["method"] = "POST"
			post["request"].(map[string]any)["hasPostData"] = true
			f.server.emit(p1.sessionID, "Network.requestWillBeSent", post)
			f.server.emit(p1.sessionID, "Network.loadingFinished", map[string]any{"requestId": "req-1", "timestamp": 10.5, "encodedDataLength": 2})
			flushPageEvents(t, f, p1)

			_, _, err := s.NetworkGet(callCtx, "p1", &leapmuxv1.BrowserNetworkGetQuery{
				RequestId:     "req-1",
				IncludeBodies: true,
			})
			close(returned)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestTextInputAtRejectsInvalidCoordinatesBeforeOpening(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-invalid-touch", "")
	for _, at := range []*leapmuxv1.BrowserPoint{nil, {X: -1}, {Y: math.NaN()}, {X: math.Inf(1)}, {Y: math.MaxFloat64}} {
		_, _, err := s.TextInputAt(t.Context(), "", at)
		var argErr *ArgumentError
		require.ErrorAs(t, err, &argErr)
	}
	assert.Empty(t, f.server.callLog("Target.createTarget"))
}

func TestTextInputAtReleasesTheNodeWhenInspectionFails(t *testing.T) {
	t.Parallel()
	f := newSessionFixture(t, nil)
	s := f.session("tab-touch-failure", "")
	f.open(s)
	scriptActionTarget(f, &actionTarget{functions: map[string][]any{
		textInputAtFn: {errors.New("the field disappeared")},
	}})

	got, target, err := s.TextInputAt(t.Context(), "p1", &leapmuxv1.BrowserPoint{X: 12, Y: 30})
	require.ErrorContains(t, err, "the field disappeared")
	assert.False(t, got)
	assert.Equal(t, "p1", target.GetPageId())
	releases := f.server.callLog("Runtime.releaseObject")
	require.Len(t, releases, 1)
	assert.JSONEq(t, `{"objectId":"node-77"}`, string(releases[0].params))
	assert.Zero(t, f.server.called("DOM.focus"))
}
