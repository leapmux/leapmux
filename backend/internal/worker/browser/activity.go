package browser

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The activity log records an agent's actions and outcomes. The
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
		out.Entries = append(out.Entries, proto.CloneOf(e))
	}
	return out, nil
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
		Verb:       actionVerb(req),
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
	rec := s.recording
	s.mu.Unlock()
	if rec != nil {
		s.m.recorder.recordAction(rec, entry)
	}
	s.changed()
}

// appendActivityLocked applies the reply size limit to each entry before
// storing it. The caller holds mu.
func (s *Session) appendActivityLocked(entry *leapmuxv1.BrowserActivityEntry) {
	entry.AgentId = capUTF8(entry.AgentId, activityExcerptBytes)
	entry.Verb = capUTF8(entry.Verb, activityExcerptBytes)
	entry.Origin = capUTF8(entry.Origin, activityExcerptBytes)
	entry.Ref = capUTF8(entry.Ref, activityExcerptBytes)
	entry.Element = capUTF8(entry.Element, activityExcerptBytes)
	entry.Result = capUTF8(entry.Result, activityExcerptBytes)
	entry.Seq = s.activity.add(entry)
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
		if pageAction := req.GetPage(); pageAction != nil {
			switch pageAction.GetOperation() {
			case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE:
				pageID = pageAction.GetPageId()
			case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_UNSPECIFIED, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW:
			}
		}
	}
	if pageID == "" {
		pageID = s.active
	}
	if p := s.readyPageLocked(pageID); p != nil {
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

// actionVerb is the CLI verb of an action, such as "click" or "page new".
func actionVerb(req *leapmuxv1.ActOnBrowserRequest) string {
	return specForAction(req).verb
}

func historyStepVerb(step leapmuxv1.BrowserHistoryStep) string {
	switch step {
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK:
		return "back"
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD:
		return "forward"
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD:
		return "reload"
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP:
		return "stop"
	default:
		return "unspecified"
	}
}

func pageOperationVerb(op leapmuxv1.BrowserPageOperation) string {
	switch op {
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW:
		return "new"
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT:
		return "select"
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE:
		return "close"
	default:
		return "unspecified"
	}
}

func recordOperationVerb(op leapmuxv1.BrowserRecordOperation) string {
	switch op {
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START:
		return "start"
	case leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_STOP:
		return "stop"
	default:
		return "unspecified"
	}
}

func windowOperationVerb(op leapmuxv1.BrowserWindowOperation) string {
	switch op {
	case leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_SHOW:
		return "show"
	case leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_HIDE:
		return "hide"
	default:
		return "unspecified"
	}
}

// describeTarget gives the ref and the element that an action targets. A
// drag lists both of its elements.
func (s *Session) describeTarget(req *leapmuxv1.ActOnBrowserRequest) (string, string) {
	if fn := specForAction(req).describeTarget; fn != nil {
		return fn(s)
	}
	return "", ""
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
