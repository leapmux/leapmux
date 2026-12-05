package browser

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/chromedp/cdproto/network"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

const (
	// defaultConsoleLimit and maxConsoleLimit are BrowserConsoleQuery.limit's
	// default and maximum.
	defaultConsoleLimit = 100
	maxConsoleLimit     = consoleRingSize
	// defaultNetworkLimit and maxNetworkLimit are
	// BrowserNetworkListQuery.limit's default and maximum.
	defaultNetworkLimit = 100
	maxNetworkLimit     = networkRingSize
	// defaultBodyBytes and maxBodyBytes are
	// BrowserNetworkGetQuery.max_body_bytes' default and maximum.
	defaultBodyBytes = 64 << 10
	maxBodyBytes     = 4 << 20
	// redactedValue replaces a header value that no caller reads.
	redactedValue = "[redacted]"
)

// ArgumentError is a request whose arguments are invalid.
type ArgumentError struct{ Message string }

func (e *ArgumentError) Error() string { return e.Message }

// secretHeaders are the headers whose values no caller reads, the user
// included: the value of a session cookie or a token in a transcript is a
// credential.
var secretHeaders = map[string]bool{
	"cookie":              true,
	"set-cookie":          true,
	"authorization":       true,
	"proxy-authorization": true,
}

// limitOf applies a query's limit: 0 selects def, and a value outside 1..max
// is an ArgumentError.
func limitOf(limit int32, def, maxLimit int, what string) (int, error) {
	if limit == 0 {
		return def, nil
	}
	if limit < 0 || int(limit) > maxLimit {
		return 0, &ArgumentError{Message: fmt.Sprintf("%s must be between 1 and %d", what, maxLimit)}
	}
	return int(limit), nil
}

// Console reads a page's console ring for caller, the active page for an
// empty id. Without include_read it returns only the entries that caller has
// not read yet, and it moves caller's cursor past what it returns.
func (s *Session) Console(pageID, caller string, q *leapmuxv1.BrowserConsoleQuery) (*leapmuxv1.BrowserConsoleResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	limit, err := limitOf(q.GetLimit(), defaultConsoleLimit, maxConsoleLimit, "the console limit")
	if err != nil {
		return nil, target, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	minLevel := q.GetMinLevel()
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, truncated := p.console.read(caller, q.GetIncludeRead(), limit, func(e *leapmuxv1.BrowserConsoleEntry) bool {
		return consoleSeverity(e.GetLevel()) >= consoleSeverity(minLevel)
	})
	out := &leapmuxv1.BrowserConsoleResult{Truncated: truncated}
	for _, e := range entries {
		out.Entries = append(out.Entries, cloneConsoleEntry(e))
	}
	return out, target, nil
}

// consoleSeverity orders the console levels from the least to the most
// severe; UNSPECIFIED is below every level, so a query without a minimum
// keeps every entry.
func consoleSeverity(level leapmuxv1.BrowserConsoleLevel) int {
	switch level {
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_DEBUG:
		return 1
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_INFO:
		return 2
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_WARNING:
		return 3
	case leapmuxv1.BrowserConsoleLevel_BROWSER_CONSOLE_LEVEL_ERROR:
		return 4
	default:
		return 0
	}
}

func cloneConsoleEntry(e *leapmuxv1.BrowserConsoleEntry) *leapmuxv1.BrowserConsoleEntry {
	return &leapmuxv1.BrowserConsoleEntry{Seq: e.GetSeq(), Level: e.GetLevel(), Text: e.GetText(), Url: e.GetUrl(), Line: e.GetLine(), TimeUnixMs: e.GetTimeUnixMs()}
}

// failed reports whether a request failed: a network error, or an HTTP
// status of 400 or more.
func (n *networkEntry) failed() bool {
	return n.entry.GetFailure() != "" || n.entry.GetStatus() >= 400
}

func cloneNetworkEntry(e *leapmuxv1.BrowserNetworkEntry) *leapmuxv1.BrowserNetworkEntry {
	return &leapmuxv1.BrowserNetworkEntry{
		RequestId:    e.GetRequestId(),
		Method:       e.GetMethod(),
		Url:          e.GetUrl(),
		Status:       e.GetStatus(),
		ResourceType: e.GetResourceType(),
		Failure:      e.GetFailure(),
		StartUnixMs:  e.GetStartUnixMs(),
		DurationMs:   e.GetDurationMs(),
		EncodedBytes: e.GetEncodedBytes(),
	}
}

// NetworkList reads a page's network ring for caller, with the same cursor
// rules as Console.
func (s *Session) NetworkList(pageID, caller string, q *leapmuxv1.BrowserNetworkListQuery) (*leapmuxv1.BrowserNetworkListResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	limit, err := limitOf(q.GetLimit(), defaultNetworkLimit, maxNetworkLimit, "the network limit")
	if err != nil {
		return nil, target, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	contains := q.GetUrlContains()
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, truncated := p.network.read(caller, q.GetIncludeRead(), limit, func(n *networkEntry) bool {
		if q.GetFailedOnly() && !n.failed() {
			return false
		}
		return contains == "" || strings.Contains(n.entry.GetUrl(), contains)
	})
	out := &leapmuxv1.BrowserNetworkListResult{Truncated: truncated}
	for _, n := range entries {
		out.Entries = append(out.Entries, cloneNetworkEntry(n.entry))
	}
	return out, target, nil
}

// NetworkGet reads one request of a page, with its headers and, when asked,
// its bodies. The values of the secret headers are redacted for every caller.
// For an agent, a request that the page sent while the user controlled the
// tab, or just after a hand-back, is withheld: no body, and every header
// value redacted.
func (s *Session) NetworkGet(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserNetworkGetQuery) (*leapmuxv1.BrowserNetworkGetResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	maxBytes, err := limitOf(q.GetMaxBodyBytes(), defaultBodyBytes, maxBodyBytes, "max_body_bytes")
	if err != nil {
		return nil, target, err
	}
	if q.GetRequestId() == "" {
		return nil, target, &ArgumentError{Message: "request_id is required"}
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	s.mu.Lock()
	n := p.requests[network.RequestID(q.GetRequestId())]
	if n == nil {
		s.mu.Unlock()
		return nil, target, &NotFoundError{Message: fmt.Sprintf("the page has no request %s; list them with `leapmux browser network`", q.GetRequestId())}
	}
	withheld := n.withheld && caller != UserCaller
	out := &leapmuxv1.BrowserNetworkGetResult{
		Entry:           cloneNetworkEntry(n.entry),
		RequestHeaders:  headerList(n.requestHeaders, withheld),
		ResponseHeaders: headerList(n.responseHeaders, withheld),
		Withheld:        withheld,
	}
	sessionID, hasPostData, finished := n.sessionID, n.hasPostData, n.finished
	s.mu.Unlock()
	if withheld || !q.GetIncludeBodies() {
		return out, target, nil
	}
	if hasPostData {
		var post network.GetRequestPostDataResult
		if err := p.callOn(ctx, sessionID, network.CommandGetRequestPostData, &network.GetRequestPostDataParams{RequestID: network.RequestID(q.GetRequestId())}, &post); err == nil {
			out.RequestBody, out.BodyTruncated = capBody(post.PostData, maxBytes, out.GetBodyTruncated())
		}
	}
	if finished && out.GetEntry().GetFailure() == "" {
		var body network.GetResponseBodyResult
		if err := p.callOn(ctx, sessionID, network.CommandGetResponseBody, &network.GetResponseBodyParams{RequestID: network.RequestID(q.GetRequestId())}, &body); err == nil {
			// cdproto decodes a base64 body itself.
			out.ResponseBody, out.BodyTruncated = capBody(body.Body, maxBytes, out.GetBodyTruncated())
		}
	}
	return out, target, nil
}

// capBody cuts data to maxBytes and reports whether any body was cut.
func capBody(data []byte, maxBytes int, truncated bool) ([]byte, bool) {
	if len(data) > maxBytes {
		return data[:maxBytes], true
	}
	return data, truncated
}

// headerList sorts headers by name and redacts the secret ones, or every
// value when withheld.
func headerList(headers map[string]string, withheld bool) []*leapmuxv1.BrowserHeader {
	out := make([]*leapmuxv1.BrowserHeader, 0, len(headers))
	for name, value := range headers {
		if withheld || secretHeaders[strings.ToLower(name)] {
			value = redactedValue
		}
		out = append(out, &leapmuxv1.BrowserHeader{Name: name, Value: value})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].GetName() < out[j].GetName() })
	return out
}

const elementVisibilityJS = `function isVisible(element) {
	const rect = element.getBoundingClientRect();
	const style = getComputedStyle(element);
	return rect.width > 0 && rect.height > 0 && style.visibility !== 'hidden' && style.visibility !== 'collapse' && style.display !== 'none';
}`

// readFn reads one field of an element. It also reports whether the element
// is a password field (password.go), whose value an agent never reads.
const readFn = `function(field, attribute) {
	` + passwordFieldJS + `
	` + elementVisibilityJS + `
	` + elementDisabledJS + `
	const e = this;
	const password = isPasswordField(e);
	switch (field) {
	case 'text':
		return {value: e.innerText ?? e.textContent ?? '', present: true, password};
	case 'value':
		if (!('value' in e)) return {error: 'no-value'};
		return {value: String(e.value), present: true, password};
	case 'attribute':
		return {value: e.getAttribute(attribute) ?? '', present: e.hasAttribute(attribute), password};
	case 'visible':
		return {value: String(isVisible(e)), present: true};
	case 'enabled':
		return {value: String(!isDisabled(e)), present: true};
	case 'checked':
		if (e.tagName === 'INPUT' && (e.type === 'checkbox' || e.type === 'radio')) return {value: String(e.checked), present: true};
		return {value: String(e.getAttribute('aria-checked') === 'true'), present: true};
	}
	return {error: 'field'};
}`

type readOutcome struct {
	Value    string `json:"value"`
	Present  bool   `json:"present"`
	Password bool   `json:"password"`
	Error    string `json:"error"`
}

// Read reads one field of an element, or the page's selected text. An agent
// never reads the value of a password field, by the VALUE field or by its
// value attribute.
func (s *Session) Read(ctx context.Context, actor Actor, pageID string, q *leapmuxv1.BrowserReadQuery) (*leapmuxv1.BrowserReadResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	field := q.GetField()
	if field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_UNSPECIFIED {
		return nil, target, &ArgumentError{Message: "the field to read is missing"}
	}
	if field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE && q.GetAttribute() == "" {
		return nil, target, &ArgumentError{Message: "the attribute to read is missing"}
	}
	if field != leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION && q.GetRef() == "" {
		return nil, target, &ArgumentError{Message: "the read needs the ref of an element"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, target, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return nil, target, err
	}
	target = s.targetInfo(p)
	if field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION {
		var text string
		if err := p.isolatedEval(ctx, "String(getSelection())", &text); err != nil {
			return nil, target, err
		}
		return &leapmuxv1.BrowserReadResult{Value: text, Present: true}, target, nil
	}
	e, err := p.resolveRef(ctx, q.GetRef())
	if err != nil {
		return nil, target, err
	}
	defer e.release(ctx)
	if field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX {
		box, err := e.box(ctx)
		if err != nil {
			return nil, target, err
		}
		return &leapmuxv1.BrowserReadResult{Present: box != nil, Box: box}, target, nil
	}
	name := strings.ToLower(strings.TrimPrefix(field.String(), "BROWSER_READ_FIELD_"))
	var out readOutcome
	if err := e.callOn(ctx, readFn, &out, jsonArg(name), jsonArg(q.GetAttribute())); err != nil {
		return nil, target, err
	}
	switch out.Error {
	case "":
	case "no-value":
		return nil, target, &ActionError{Message: "the element has no value; read its text instead"}
	default:
		return nil, target, &ArgumentError{Message: fmt.Sprintf("the field %s cannot be read", field)}
	}
	if !actor.User && out.Password && (field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE ||
		(field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE && strings.EqualFold(q.GetAttribute(), "value"))) {
		return nil, target, &RefusedError{Message: msgPasswordWithheld}
	}
	return &leapmuxv1.BrowserReadResult{Value: out.Value, Present: out.Present}, target, nil
}
