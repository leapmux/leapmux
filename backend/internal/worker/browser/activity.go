package browser

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The activity log records an agent's actions and approval outcomes. The
// session keeps the newest entries until its tab closes or the Worker stops.

const (
	// maxActivityEntries caps a session's log; the oldest entry leaves first.
	maxActivityEntries = contracts.BrowserActivityMaxEntries
	// defaultActivityLimit and maxActivityLimit are BrowserActivityQuery.limit's
	// default and maximum.
	defaultActivityLimit = 50
	maxActivityLimit     = maxActivityEntries
	// activityExcerptBytes caps each variable-length excerpt. A reply with
	// every retained entry still fits within the channel's message limit.
	activityExcerptBytes = 1536
	// activityOK is the result of an action that succeeded.
	activityOK = "ok"
)

// Activity returns the newest entries of the session's log, oldest first.
func (s *Session) Activity(q *leapmuxv1.BrowserActivityQuery) (*leapmuxv1.BrowserActivityResult, error) {
	limit, err := limitOf(q.GetLimit(), defaultActivityLimit, maxActivityLimit, "the activity limit")
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	entries := s.activity.newest(limit)
	s.mu.Unlock()
	out := &leapmuxv1.BrowserActivityResult{Entries: make([]*leapmuxv1.BrowserActivityEntry, 0, len(entries))}
	for _, e := range entries {
		out.Entries = append(out.Entries, cloneActivityEntry(e))
	}
	return out, nil
}

func cloneActivityEntry(e *leapmuxv1.BrowserActivityEntry) *leapmuxv1.BrowserActivityEntry {
	return &leapmuxv1.BrowserActivityEntry{
		Seq:        e.GetSeq(),
		TimeUnixMs: e.GetTimeUnixMs(),
		AgentId:    e.GetAgentId(),
		Verb:       e.GetVerb(),
		Origin:     e.GetOrigin(),
		Ref:        e.GetRef(),
		Element:    e.GetElement(),
		Result:     e.GetResult(),
	}
}

// newest returns the last n entries of the ring, oldest first.
func (r *ring[T]) newest(n int) []T {
	start := max(0, len(r.entries)-n)
	out := make([]T, 0, len(r.entries)-start)
	for _, item := range r.entries[start:] {
		out = append(out, item.value)
	}
	return out
}

// beginActivity captures the time, agent, verb, and element before an action
// can move the page or invalidate the ref. The action can replace the initial
// origin once it resolves its target. A user's action gives nil.
func (s *Session) beginActivity(actor Actor, req *leapmuxv1.ActOnBrowserRequest) *leapmuxv1.BrowserActivityEntry {
	if actor.User {
		return nil
	}
	entry := &leapmuxv1.BrowserActivityEntry{
		TimeUnixMs: s.m.clock.Now().UnixMilli(),
		AgentId:    actor.AgentTabID,
		Verb:       ActionVerb(req),
		Origin:     urlOrigin(s.actionURL(req)),
	}
	entry.Ref, entry.Element = s.describeTarget(req)
	return entry
}

// finishActivity appends an entry that beginActivity captured, with the
// action's outcome, and publishes the new activity_seq. A nil entry, which a
// user's action gives, appends nothing.
func (s *Session) finishActivity(entry *leapmuxv1.BrowserActivityEntry, err error) {
	if entry == nil {
		return
	}
	entry.Result = activityOK
	if err != nil {
		entry.Result = err.Error()
	}
	s.mu.Lock()
	s.appendActivityLocked(entry)
	s.mu.Unlock()
	s.changed()
}

// appendActivityLocked applies the reply size limit to each entry before
// storing it. The caller holds mu.
func (s *Session) appendActivityLocked(entry *leapmuxv1.BrowserActivityEntry) {
	entry.AgentId = activityExcerpt(entry.AgentId)
	entry.Verb = activityExcerpt(entry.Verb)
	entry.Origin = activityExcerpt(entry.Origin)
	entry.Ref = activityExcerpt(entry.Ref)
	entry.Element = activityExcerpt(entry.Element)
	entry.Result = activityExcerpt(entry.Result)
	entry.Seq = s.activity.add(entry)
}

// logApprovalLocked appends the outcome in the same state change that
// removed the approval from the waiting list.
func (s *Session) logApprovalLocked(approval *leapmuxv1.BrowserApproval, outcome approvalOutcome) {
	kind := strings.TrimPrefix(approval.GetKind().String(), "BROWSER_APPROVAL_KIND_")
	entry := &leapmuxv1.BrowserActivityEntry{
		TimeUnixMs: s.m.clock.Now().UnixMilli(),
		AgentId:    approval.GetAgentId(),
		Verb:       "approve " + strings.ToLower(strings.ReplaceAll(kind, "_", " ")),
		Origin:     urlOrigin(approval.GetOrigin()),
		Result:     "allowed once",
	}
	if err := outcome.refusal(); err != nil {
		entry.Result = err.Error()
	} else if outcome.decision == leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN {
		entry.Result = "allowed for this tab"
	}
	s.appendActivityLocked(entry)
}

// recordActivityFrameOrigins records distinct frame origins in target order.
// A drag across origins lists the source origin before the destination.
func recordActivityFrameOrigins(entry *leapmuxv1.BrowserActivityEntry, frames []reachedFrame) {
	if entry == nil || len(frames) == 0 {
		return
	}
	origins := make([]string, 0, len(frames))
	seen := make(map[string]bool, len(frames))
	for _, f := range frames {
		origin := urlOrigin(f.origin)
		if !seen[origin] {
			seen[origin] = true
			origins = append(origins, origin)
		}
	}
	if len(origins) > 1 {
		for i := range origins {
			origins[i] = siteText(origins[i])
		}
	}
	entry.Origin = strings.Join(origins, ", ")
}

// activityExcerpt keeps a valid UTF-8 prefix and flags omitted text.
func activityExcerpt(text string) string {
	if len(text) <= activityExcerptBytes && utf8.ValidString(text) {
		return text
	}
	const ellipsis = "…"
	limit := activityExcerptBytes - len(ellipsis)
	end := 0
	for end < len(text) {
		r, size := utf8.DecodeRuneInString(text[end:])
		if end+size > limit || (r == utf8.RuneError && size == 1) {
			break
		}
		end += size
	}
	return text[:end] + ellipsis
}

// LogRefusal records an agent's action that its caller refused before the
// session ran it, such as an upload of a file outside the agent's working
// directory, so the log holds every action that an agent asked for.
func (s *Session) LogRefusal(actor Actor, req *leapmuxv1.ActOnBrowserRequest, err error) {
	s.finishActivity(s.beginActivity(actor, req), err)
}

// logRawCDP records what a raw CDP client did (cdpproxy.go): its connection,
// its end, or a Target call. The client has no identity but its URL's token,
// so the entry states the caller that opened the endpoint: an agent, or
// nobody for the user. Unlike a user's action, a raw client that the user
// opened is logged too, because anything that holds the URL acts through it.
func (s *Session) logRawCDP(opener Actor, verb, origin string, err error) {
	s.finishActivity(&leapmuxv1.BrowserActivityEntry{
		TimeUnixMs: s.m.clock.Now().UnixMilli(),
		AgentId:    opener.AgentTabID,
		Verb:       verb,
		Origin:     origin,
	}, err)
}

// actionURL is the URL that an action acts at: the destination of a
// navigation, or else the URL of the page that it targets. A session that has
// no page yet acts at its stored URL.
func (s *Session) actionURL(req *leapmuxv1.ActOnBrowserRequest) string {
	if url, ok := activityNavigationURL(req); ok {
		return url
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pageID := req.GetTarget().GetPageId()
	if pageID == "" {
		pageID = s.active
	}
	if p := s.pages[pageID]; p != nil {
		return p.url
	}
	return s.url
}

func activityNavigationURL(req *leapmuxv1.ActOnBrowserRequest) (string, bool) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_NavigateUrl:
		return a.NavigateUrl, true
	case *leapmuxv1.ActOnBrowserRequest_Page:
		if a.Page.GetOperation() == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW {
			if a.Page.GetUrl() == "" {
				return AboutBlank, true
			}
			return a.Page.GetUrl(), true
		}
	}
	return "", false
}

// urlOrigin is the origin of a URL, such as "https://github.com", as the log
// states it. about:blank is its own origin; any other URL with no host, or one
// that does not parse, has none, so the log never holds a whole URL, which
// can carry a token.
func urlOrigin(raw string) string {
	origin, host := originOf(raw)
	if host == "" && raw != AboutBlank {
		return ""
	}
	return origin
}

// ActionVerb is the CLI verb of an action, such as "click" or "page new".
func ActionVerb(req *leapmuxv1.ActOnBrowserRequest) string {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_NavigateUrl:
		return "goto"
	case *leapmuxv1.ActOnBrowserRequest_History:
		return strings.ToLower(strings.TrimPrefix(a.History.String(), "BROWSER_HISTORY_STEP_"))
	case *leapmuxv1.ActOnBrowserRequest_Click:
		if a.Click.GetClickCount() >= 2 {
			return "dblclick"
		}
		return "click"
	case *leapmuxv1.ActOnBrowserRequest_Hover:
		return "hover"
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return "fill"
	case *leapmuxv1.ActOnBrowserRequest_Type:
		return "type"
	case *leapmuxv1.ActOnBrowserRequest_Press:
		return "press"
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return "select"
	case *leapmuxv1.ActOnBrowserRequest_Check:
		if a.Check.GetChecked() {
			return "check"
		}
		return "uncheck"
	case *leapmuxv1.ActOnBrowserRequest_Scroll:
		return "scroll"
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		return "drag"
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return "upload"
	case *leapmuxv1.ActOnBrowserRequest_Dialog:
		if a.Dialog.GetAccept() {
			return "dialog accept"
		}
		return "dialog dismiss"
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		return "eval"
	case *leapmuxv1.ActOnBrowserRequest_Page:
		return "page " + strings.ToLower(strings.TrimPrefix(a.Page.GetOperation().String(), "BROWSER_PAGE_OPERATION_"))
	case *leapmuxv1.ActOnBrowserRequest_Viewport:
		return "viewport"
	case *leapmuxv1.ActOnBrowserRequest_SelectPopup:
		return "select popup"
	case *leapmuxv1.ActOnBrowserRequest_Handoff:
		return "handoff"
	case *leapmuxv1.ActOnBrowserRequest_Record:
		return "record " + strings.ToLower(strings.TrimPrefix(a.Record.GetOperation().String(), "BROWSER_RECORD_OPERATION_"))
	case *leapmuxv1.ActOnBrowserRequest_Window:
		return "window " + strings.ToLower(strings.TrimPrefix(a.Window.GetOperation().String(), "BROWSER_WINDOW_OPERATION_"))
	default:
		return "unknown"
	}
}

// inspectReadVerbs are the CLI commands of the read fields.
var inspectReadVerbs = map[leapmuxv1.BrowserReadField]string{
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_TEXT:      "get text",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VALUE:     "get value",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ATTRIBUTE: "get attr",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_BOX:       "get box",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_SELECTION: "get selection",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_VISIBLE:   "is visible",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_ENABLED:   "is enabled",
	leapmuxv1.BrowserReadField_BROWSER_READ_FIELD_CHECKED:   "is checked",
}

// InspectVerb is the CLI command of a read of a page, such as "snapshot" or
// "get text": what an OPEN approval shows the user as the waiting call.
func InspectVerb(req *leapmuxv1.InspectBrowserRequest) string {
	switch q := req.GetQuery().(type) {
	case *leapmuxv1.InspectBrowserRequest_Snapshot:
		return "snapshot"
	case *leapmuxv1.InspectBrowserRequest_Find:
		return "find"
	case *leapmuxv1.InspectBrowserRequest_Screenshot:
		return "screenshot"
	case *leapmuxv1.InspectBrowserRequest_Console:
		return "console"
	case *leapmuxv1.InspectBrowserRequest_NetworkList:
		return "network list"
	case *leapmuxv1.InspectBrowserRequest_NetworkGet:
		return "network show"
	case *leapmuxv1.InspectBrowserRequest_Read:
		if verb, ok := inspectReadVerbs[q.Read.GetField()]; ok {
			return verb
		}
		return "get"
	case *leapmuxv1.InspectBrowserRequest_Picks:
		return "picks"
	case *leapmuxv1.InspectBrowserRequest_Activity:
		return "log"
	case *leapmuxv1.InspectBrowserRequest_Downloads:
		return "downloads"
	case *leapmuxv1.InspectBrowserRequest_Recordings:
		return "record list"
	default:
		return "read the page"
	}
}

// describeTarget gives the ref and the element that an action targets. A
// drag names both of its elements.
func (s *Session) describeTarget(req *leapmuxv1.ActOnBrowserRequest) (string, string) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Click:
		return s.describeLocator(a.Click.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Hover:
		return s.describeLocator(a.Hover.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return s.describeLocator(a.Fill.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Type:
		return s.describeLocator(a.Type.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Press:
		return s.describeLocator(a.Press.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return s.describeLocator(a.Select.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Check:
		return s.describeLocator(a.Check.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Scroll:
		return s.describeLocator(a.Scroll.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return s.describeLocator(a.Upload.GetLocator())
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		return s.describeLocator(a.Eval.GetElement())
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		ref, from := s.describeLocator(a.Drag.GetFrom())
		_, to := s.describeLocator(a.Drag.GetTo())
		if from == "" && to == "" {
			return ref, ""
		}
		return ref, from + " → " + to
	default:
		return "", ""
	}
}

// describeLocator gives a locator's ref and its element: for a ref, the role
// and the name that its snapshot showed, such as `button "Save"`; for a CSS
// selector or a point, the locator as the CLI spells it, since no role and
// name were read for it.
func (s *Session) describeLocator(loc *leapmuxv1.BrowserLocator) (string, string) {
	switch l := loc.GetLocator().(type) {
	case *leapmuxv1.BrowserLocator_Ref:
		ref := strings.TrimPrefix(l.Ref, "@")
		node, err := s.refs.Resolve(ref)
		if err != nil || node.Role == "" {
			return ref, ""
		}
		if node.Name == "" {
			return ref, node.Role
		}
		return ref, node.Role + " " + quoteName(node.Name)
	case *leapmuxv1.BrowserLocator_Selector:
		return "", "css=" + l.Selector
	case *leapmuxv1.BrowserLocator_Point:
		return "", fmt.Sprintf("%g,%g", l.Point.GetX(), l.Point.GetY())
	default:
		return "", ""
	}
}
