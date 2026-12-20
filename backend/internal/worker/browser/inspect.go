package browser

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/chromedp/cdproto/network"
	"google.golang.org/protobuf/proto"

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

// Console opens the session if needed and reads a page's console ring for
// caller, the active page for an empty id. Without include_read it returns
// only the entries that caller has not read yet, and it moves caller's cursor
// past what it returns.
func (s *Session) Console(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserConsoleQuery) (*leapmuxv1.BrowserConsoleResult, *leapmuxv1.BrowserTargetInfo, error) {
	limit, err := limitOf(q.GetLimit(), defaultConsoleLimit, maxConsoleLimit, "the console limit")
	if err != nil {
		return nil, nil, err
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, nil, err
	}
	entries, truncated, target, err := s.readConsole(pageID, q.GetMinLevel(), func(p *Page, keep func(*leapmuxv1.BrowserConsoleEntry) bool) ([]*leapmuxv1.BrowserConsoleEntry, bool) {
		return p.console.read(caller, q.GetIncludeRead(), limit, keep)
	})
	if err != nil {
		return nil, target, err
	}
	return &leapmuxv1.BrowserConsoleResult{Entries: entries, Truncated: truncated}, target, nil
}

func (s *Session) readConsole(
	pageID string,
	minLevel leapmuxv1.BrowserConsoleLevel,
	fetch func(*Page, func(*leapmuxv1.BrowserConsoleEntry) bool) ([]*leapmuxv1.BrowserConsoleEntry, bool),
) ([]*leapmuxv1.BrowserConsoleEntry, bool, *leapmuxv1.BrowserTargetInfo, error) {
	p, err := s.page(pageID)
	if err != nil {
		return nil, false, nil, err
	}
	target := s.targetInfo(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, truncated := fetch(p, func(e *leapmuxv1.BrowserConsoleEntry) bool {
		return consoleSeverity(e.GetLevel()) >= consoleSeverity(minLevel)
	})
	out := make([]*leapmuxv1.BrowserConsoleEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, proto.CloneOf(e))
	}
	return out, truncated, target, nil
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

// networkEntryFailed reports whether a request failed: a network error, or an
// HTTP status of 400 or more.
func networkEntryFailed(e *leapmuxv1.BrowserNetworkEntry) bool {
	return e.GetFailure() != "" || e.GetStatus() >= 400
}

func (n *networkEntry) failed() bool {
	return networkEntryFailed(n.entry)
}

// NetworkList opens the session if needed and reads a page's network ring for
// caller, with the same cursor rules as Console.
func (s *Session) NetworkList(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserNetworkListQuery) (*leapmuxv1.BrowserNetworkListResult, *leapmuxv1.BrowserTargetInfo, error) {
	limit, err := limitOf(q.GetLimit(), defaultNetworkLimit, maxNetworkLimit, "the network limit")
	if err != nil {
		return nil, nil, err
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, nil, err
	}
	entries, truncated, target, err := s.readNetwork(pageID, q.GetFailedOnly(), q.GetUrlContains(), func(p *Page, keep func(*networkEntry) bool) ([]*networkEntry, bool) {
		return p.network.read(caller, q.GetIncludeRead(), limit, keep)
	})
	if err != nil {
		return nil, target, err
	}
	return &leapmuxv1.BrowserNetworkListResult{Entries: entries, Truncated: truncated}, target, nil
}

func (s *Session) readNetwork(
	pageID string,
	failedOnly bool,
	urlContains string,
	fetch func(*Page, func(*networkEntry) bool) ([]*networkEntry, bool),
) ([]*leapmuxv1.BrowserNetworkEntry, bool, *leapmuxv1.BrowserTargetInfo, error) {
	p, err := s.page(pageID)
	if err != nil {
		return nil, false, nil, err
	}
	target := s.targetInfo(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, truncated := fetch(p, func(n *networkEntry) bool {
		if failedOnly && !n.failed() {
			return false
		}
		return urlContains == "" || strings.Contains(n.entry.GetUrl(), urlContains)
	})
	out := make([]*leapmuxv1.BrowserNetworkEntry, 0, len(entries))
	for _, n := range entries {
		out = append(out, proto.CloneOf(n.entry))
	}
	return out, truncated, target, nil
}

// snapshotConsole reads a page's console ring without advancing any caller cursor.
func (s *Session) snapshotConsole(pageID string, minLevel leapmuxv1.BrowserConsoleLevel, limit int) ([]*leapmuxv1.BrowserConsoleEntry, bool, *leapmuxv1.BrowserTargetInfo, error) {
	return s.readConsole(pageID, minLevel, func(p *Page, keep func(*leapmuxv1.BrowserConsoleEntry) bool) ([]*leapmuxv1.BrowserConsoleEntry, bool) {
		return p.console.snapshot(limit, keep)
	})
}

// snapshotNetwork reads a page's network ring without advancing any caller cursor.
func (s *Session) snapshotNetwork(pageID string, failedOnly bool, limit int) ([]*leapmuxv1.BrowserNetworkEntry, bool, *leapmuxv1.BrowserTargetInfo, error) {
	return s.readNetwork(pageID, failedOnly, "", func(p *Page, keep func(*networkEntry) bool) ([]*networkEntry, bool) {
		return p.network.snapshot(limit, keep)
	})
}

// NetworkGet reads one request of a page, with its headers and, when asked,
// its bodies. The values of the secret headers are redacted for every caller.
func (s *Session) NetworkGet(ctx context.Context, pageID string, q *leapmuxv1.BrowserNetworkGetQuery) (*leapmuxv1.BrowserNetworkGetResult, *leapmuxv1.BrowserTargetInfo, error) {
	var target *leapmuxv1.BrowserTargetInfo
	maxBytes, err := limitOf(q.GetMaxBodyBytes(), defaultBodyBytes, maxBodyBytes, "max_body_bytes")
	if err != nil {
		return nil, target, err
	}
	if q.GetRequestId() == "" {
		return nil, target, &ArgumentError{Message: "request_id is required"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, target, err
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

	out := &leapmuxv1.BrowserNetworkGetResult{
		Entry:           proto.CloneOf(n.entry),
		RequestHeaders:  headerList(n.requestHeaders),
		ResponseHeaders: headerList(n.responseHeaders),
	}
	sessionID, hasPostData, finished := n.sessionID, n.hasPostData, n.finished
	s.mu.Unlock()
	if !q.GetIncludeBodies() {
		return out, target, nil
	}
	if hasPostData {
		var post network.GetRequestPostDataResult
		err := p.callOn(ctx, sessionID, network.CommandGetRequestPostData, &network.GetRequestPostDataParams{RequestID: network.RequestID(q.GetRequestId())}, &post)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, target, err
			}
		} else {
			out.RequestBody, out.BodyTruncated = capBody(post.PostData, maxBytes, out.GetBodyTruncated())
		}
	}
	if finished && out.GetEntry().GetFailure() == "" {
		var body network.GetResponseBodyResult
		err := p.callOn(ctx, sessionID, network.CommandGetResponseBody, &network.GetResponseBodyParams{RequestID: network.RequestID(q.GetRequestId())}, &body)
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return nil, target, err
			}
		} else {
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

// headerList sorts headers by name and redacts the values of secret headers.
func headerList(headers map[string]string) []*leapmuxv1.BrowserHeader {
	out := make([]*leapmuxv1.BrowserHeader, 0, len(headers))
	for name, value := range headers {
		if secretHeaders[strings.ToLower(name)] {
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

// readFn reads one field of an element.
const readFn = `function(field, attribute, allowPassword) {
	` + elementVisibilityJS + `
	` + elementDisabledJS + `
	` + passwordFieldJS + `
	const e = this;
	if (!allowPassword && isPasswordField(e)) {
		if (field === 'value' || field === 'text' || (field === 'attribute' && String(attribute).toLowerCase() === 'value')) {
			return {error: 'password'};
		}
	}
	switch (field) {
	case 'text': {
		if (!allowPassword && hasPasswordSubtree(e)) {
			const clone = e.cloneNode(true);
			redactPasswordSubtree(clone);
			return {value: clone.textContent ?? '', present: true};
		}
		return {value: e.innerText ?? e.textContent ?? '', present: true};
	}
	case 'value':
		if (!('value' in e)) return {error: 'no-value'};
		return {value: String(e.value), present: true};
	case 'attribute':
		return {value: e.getAttribute(attribute) ?? '', present: e.hasAttribute(attribute)};
	case 'visible':
		return {value: String(isVisible(e)), present: true};
	case 'enabled':
		return {value: String(!isDisabled(e)), present: true};
	case 'checked':
		if (e.tagName && e.tagName.toLowerCase() === 'input' && (e.type === 'checkbox' || e.type === 'radio')) return {value: String(e.checked), present: true};
		return {value: String(e.getAttribute('aria-checked') === 'true'), present: true};
	}
	return {error: 'field'};
}`

type readOutcome struct {
	Value   string `json:"value"`
	Present bool   `json:"present"`
	Error   string `json:"error"`
}

// Read reads one field of an element or the page's selected text.
func (s *Session) Read(ctx context.Context, pageID string, q *leapmuxv1.BrowserReadQuery, actor Actor) (*leapmuxv1.BrowserReadResult, *leapmuxv1.BrowserTargetInfo, error) {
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
		var out readOutcome
		if err := p.isolatedEval(ctx, readSelectionExpr(actor.User), &out); err != nil {
			return nil, target, err
		}
		if out.Error == "password" {
			return nil, target, &RefusedError{Message: "an agent cannot read the value of a password field"}
		}
		return &leapmuxv1.BrowserReadResult{Value: out.Value, Present: true}, target, nil
	}
	e, err := p.resolveRef(ctx, q.GetRef())
	if err != nil {
		return nil, target, err
	}
	defer e.release(ctx)
	if field == leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX {
		box, err := e.box(ctx)
		if cdpErrorIs(err, "Could not compute content quads.") {
			return &leapmuxv1.BrowserReadResult{Present: false}, target, nil
		}
		if err != nil {
			return nil, target, err
		}
		return &leapmuxv1.BrowserReadResult{Present: box != nil, Box: box}, target, nil
	}
	name, ok := readFieldName(field)
	if !ok {
		return nil, target, &ArgumentError{Message: fmt.Sprintf("the field %s cannot be read", field)}
	}
	var out readOutcome
	if err := e.callOn(ctx, readFn, &out, jsonArg(name), jsonArg(q.GetAttribute()), jsonArg(actor.User)); err != nil {
		return nil, target, err
	}
	switch out.Error {
	case "":
	case "password":
		return nil, target, &RefusedError{Message: "an agent cannot read the value of a password field"}
	case "no-value":
		return nil, target, &ActionError{Message: "the element has no value; read its text instead"}
	default:
		return nil, target, &ArgumentError{Message: fmt.Sprintf("the field %s cannot be read", field)}
	}
	return &leapmuxv1.BrowserReadResult{Value: out.Value, Present: out.Present}, target, nil
}

func readFieldName(field leapmuxv1.BrowserReadField) (string, bool) {
	switch field {
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT:
		return "text", true
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE:
		return "value", true
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE:
		return "attribute", true
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE:
		return "visible", true
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED:
		return "enabled", true
	case leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED:
		return "checked", true
	default:
		return "", false
	}
}

// Chromium can hit a text node or a native input's internal editor. Check
// the control that would take the tap, including a label's associated field.
// Date and time controls use pickers. Only text entry needs a soft keyboard.
const textInputAtFn = `function() {
	` + elementDisabledJS + `
	let e = this.nodeType === 1 ? this : this.parentElement;
	if (!e) return false;
	const host = e.getRootNode().host;
	if (host instanceof HTMLInputElement || host instanceof HTMLTextAreaElement) e = host;
	if (!e.closest('a[href], button, input, textarea, select')) {
		e = e.closest('label')?.control || e;
	}
	if (e instanceof HTMLInputElement || e instanceof HTMLTextAreaElement) {
		if (e.readOnly) return false;
		if (e instanceof HTMLInputElement &&
			!['text', 'search', 'tel', 'url', 'email', 'password', 'number'].includes(e.type)) return false;
	} else {
		if (!e.isContentEditable) return false;
		while (e.parentElement?.isContentEditable) e = e.parentElement;
	}
	return e.inputMode !== 'none' && !isDisabled(e);
}`

// TextInputAt checks the target in LeapMux's isolated world without reading
// a field value or changing focus. A viewer can ask before a tap completes.
func (s *Session) TextInputAt(ctx context.Context, pageID string, at *leapmuxv1.BrowserPoint) (bool, *leapmuxv1.BrowserTargetInfo, error) {
	valid := func(v float64) bool { return v >= 0 && v <= math.MaxInt32 }
	if at == nil || !valid(at.GetX()) || !valid(at.GetY()) {
		return false, nil, &ArgumentError{Message: "the touch needs valid page coordinates"}
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return false, nil, err
	}
	p, err := s.page(pageID)
	if err != nil {
		return false, nil, err
	}
	target := s.targetInfo(p)
	sessionID, hit, err := p.pointerTarget(ctx, point{at.GetX(), at.GetY()}, true)
	if hitOutsidePage(err) {
		return false, target, nil
	}
	if err != nil {
		return false, target, err
	}
	contextID, err := p.elementContext(ctx, sessionID, hit.FrameID, false)
	if err != nil {
		return false, target, err
	}
	el, err := p.resolveIn(ctx, sessionID, hit.BackendNodeID, contextID)
	if err != nil {
		return false, target, err
	}
	defer el.release(ctx)
	var acceptsText bool
	err = el.callOn(ctx, textInputAtFn, &acceptsText)
	return acceptsText, target, err
}
