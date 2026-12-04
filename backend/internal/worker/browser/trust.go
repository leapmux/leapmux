package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chromedp/cdproto/accessibility"
	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
)

// The trust zones (Design → Trust and evidence). An origin whose host is
// localhost, a name under .localhost, or a host whose recorded address class
// is LOCAL is an app origin: the app that an agent builds. Every other origin
// is read-only for agents until the user approves an action on it. The
// classification reads the class that the session's egress proxy pinned at
// the host's first dial, and never resolves a name itself, so a rebinding of
// the name cannot turn a read-only origin into an app origin.
//
// The origin that counts is the origin of each frame that an action's input
// reaches, not the page's: a frame of another site inside an app page waits
// for the user as that site's own page does. The frames come from the
// browser's frame tree, never from a script of the page, so a frame cannot
// claim another origin.

const (
	// defaultApprovalTimeout and maxApprovalTimeout are
	// ActOnBrowserRequest.approval_timeout_ms' default and maximum.
	defaultApprovalTimeout = 60 * time.Second
	maxApprovalTimeout     = 600 * time.Second
	// maxSummaryLabelBytes caps an element's name and an eval's expression in
	// an approval's summary.
	maxSummaryLabelBytes = 120

	msgApprovalDenied = "the user denied this action"
)

// trustState is the trust zone state of a session: the approvals that wait
// and the origins that the user allowed for the tab. The allowed origins last
// as long as the session, which lasts until the tab closes. Guarded by the
// session's mu.
type trustState struct {
	// waiting holds the approvals that wait, in the order of their creation.
	waiting []*pendingApproval
	allowed map[string]bool
	// admitted holds the agents that the user allowed to use the session
	// under the agent policy ASK (an OPEN approval).
	admitted map[string]bool
	issued   int
}

// pendingApproval is one approval that an agent's call waits for.
type pendingApproval struct {
	approval *leapmuxv1.BrowserApproval
	// outcome receives the one answer: the user's decision, or the error of a
	// withdrawal. It is buffered, so whoever answers never blocks.
	outcome chan approvalOutcome
}

// approvalOutcome is how an approval ended: a decision, or err when the
// Worker withdrew it.
type approvalOutcome struct {
	decision leapmuxv1.BrowserApprovalDecision
	err      error
}

// writeApproval is what the trust zones decided for an action before the
// action lock: the frames it would reach, and which origins the user approved
// for this action. A nil initialFrames means the action needed no check.
type writeApproval struct {
	initialFrames []reachedFrame
	approved      []string
}

// reachedFrame is a frame that an action's input reaches, with the origin of
// its document; origin is empty for a document whose site is unknown: an
// opaque document, or a frame that the read of the frame tree missed.
type reachedFrame struct {
	origin string
	host   string
	// main is true for the page's main frame.
	main bool
}

// movedRefusal refuses an action whose frame reached a different origin at
// the second check.
func (f reachedFrame) movedRefusal() error {
	where := "the page"
	if !f.main {
		where = "a frame of the page"
	}
	return &RefusedError{Message: fmt.Sprintf("%s moved to %s; the action did not run", where, siteText(f.origin))}
}

// siteText is an origin as a message names it.
func siteText(origin string) string {
	if origin == "" {
		return "a document whose site is unknown"
	}
	return origin
}

// writeVerb returns the CLI verb of an action that the trust zones gate:
// every action that can submit something to a page. Navigation, the read
// verbs, hover, and scroll are never gated.
func writeVerb(req *leapmuxv1.ActOnBrowserRequest) (string, bool) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Click:
		if a.Click.GetClickCount() == 2 {
			return "dblclick", true
		}
		return "click", true
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return "fill", true
	case *leapmuxv1.ActOnBrowserRequest_Type:
		return "type", true
	case *leapmuxv1.ActOnBrowserRequest_Press:
		return "press", true
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return "select", true
	case *leapmuxv1.ActOnBrowserRequest_Check:
		if !a.Check.GetChecked() {
			return "uncheck", true
		}
		return "check", true
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		return "drag", true
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return "upload", true
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		return "eval", true
	default:
		return "", false
	}
}

// validateApprovalTimeout checks ActOnBrowserRequest.approval_timeout_ms.
func validateApprovalTimeout(ms int32) error {
	if ms < 0 || time.Duration(ms)*time.Millisecond > maxApprovalTimeout {
		return &ArgumentError{Message: fmt.Sprintf("approval_timeout_ms must be between 0 and %d", maxApprovalTimeout.Milliseconds())}
	}
	return nil
}

// approvalTimeout applies the default of approval_timeout_ms.
func approvalTimeout(ms int32) time.Duration {
	if ms == 0 {
		return defaultApprovalTimeout
	}
	return time.Duration(ms) * time.Millisecond
}

// originOf returns the origin of a page URL, such as "https://github.com",
// and its host; a URL with no host, such as about:blank, is its own origin
// and has no host.
func originOf(rawURL string) (origin, host string) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return rawURL, ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host), u.Hostname()
}

// hostClass is the address class that the session recorded for host at its
// first dial; false when the session never dialed it.
func (s *Session) hostClass(host string) (AddressClass, bool) {
	proxy := s.Proxy()
	if proxy == nil {
		return ClassUnknown, false
	}
	return proxy.HostClass(host)
}

// isAppHost reports whether a host serves an app origin.
func (s *Session) isAppHost(host string) bool {
	if host == "" {
		return false
	}
	if isLocalhostName(host) {
		return true
	}
	class, ok := s.hostClass(host)
	return ok && class == ClassLocal
}

// needsApproval reports whether an agent's write on a document of an origin
// waits for the user: the origin is read-only and the user did not allow it
// for the tab. A document whose site is unknown always waits.
func (s *Session) needsApproval(origin, host string) bool {
	if s.isAppHost(host) {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.trust.allowed[origin]
}

// writeTargets returns the locators of the elements that a gated action
// writes to, and whether it writes to the element that has the focus: type
// and press with no locator send their keys there. An eval with no element
// runs in the page's main frame, and returns neither. A missing locator of an
// action that needs one stays in the list, so its resolution fails as the
// action's own would.
func writeTargets(req *leapmuxv1.ActOnBrowserRequest) (locators []*leapmuxv1.BrowserLocator, focus bool) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Click:
		return []*leapmuxv1.BrowserLocator{a.Click.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return []*leapmuxv1.BrowserLocator{a.Fill.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Type:
		if a.Type.GetLocator().GetLocator() == nil {
			return nil, true
		}
		return []*leapmuxv1.BrowserLocator{a.Type.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Press:
		if a.Press.GetLocator().GetLocator() == nil {
			return nil, true
		}
		return []*leapmuxv1.BrowserLocator{a.Press.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return []*leapmuxv1.BrowserLocator{a.Select.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Check:
		return []*leapmuxv1.BrowserLocator{a.Check.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		return []*leapmuxv1.BrowserLocator{a.Drag.GetFrom(), a.Drag.GetTo()}, false
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return []*leapmuxv1.BrowserLocator{a.Upload.GetLocator()}, false
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		if a.Eval.GetElement().GetLocator() == nil {
			return nil, false
		}
		return []*leapmuxv1.BrowserLocator{a.Eval.GetElement()}, false
	default:
		return nil, false
	}
}

// writeFrames lists the frames that a gated action's input reaches, read
// from the browser at the call:
//   - the frame whose document holds each target element;
//   - for a target element that owns a frame, such as an <iframe>, that frame
//     and every frame nested in it: a click at the element's center, or a key
//     after its focus, lands in whatever the frame shows;
//   - for keys with no target element, the frame where the focus ends;
//   - for an eval with no element, the page's main frame.
func (p *Page) writeFrames(ctx context.Context, req *leapmuxv1.ActOnBrowserRequest) ([]reachedFrame, error) {
	frames, err := p.readFrames(ctx)
	if err != nil {
		return nil, err
	}
	reached := func(id cdp.FrameID) reachedFrame {
		f := reachedFrame{main: id != "" && id == frames.main}
		if known := frames.byID[id]; known != nil {
			if known.origin == "about:srcdoc" {
				known.origin, known.host = p.readEffectiveFrameOrigin(ctx, known.ref)
			}
			f.origin, f.host = known.origin, known.host
		}
		return f
	}
	locators, focus := writeTargets(req)
	if focus {
		target, err := p.followFocus(ctx)
		if err != nil {
			return nil, err
		}
		// A focus deeper than LeapMux reads has no frame, so its site is
		// unknown.
		return []reachedFrame{reached(target.frameID)}, nil
	}
	if len(locators) == 0 {
		return []reachedFrame{reached(frames.main)}, nil
	}
	var out []reachedFrame
	for _, loc := range locators {
		e, err := p.resolveElement(ctx, loc)
		if err != nil {
			return nil, err
		}
		out = append(out, reached(e.frameID))
		var desc cdpdom.DescribeNodeResult
		if err := p.callOn(ctx, e.sessionID, cdpdom.CommandDescribeNode, &cdpdom.DescribeNodeParams{ObjectID: e.objectID}, &desc); err != nil {
			return nil, fmt.Errorf("read the target element: %w", err)
		}
		if desc.Node != nil && desc.Node.FrameID != "" {
			for _, id := range frames.subtree(desc.Node.FrameID) {
				out = append(out, reached(id))
			}
		}
	}
	return out, nil
}

// unapprovedOrigins lists, once each and in order, the origins of the frames
// that need an approval.
func (s *Session) unapprovedOrigins(reached []reachedFrame) []reachedFrame {
	var out []reachedFrame
	for _, f := range reached {
		if slices.ContainsFunc(out, func(o reachedFrame) bool { return o.origin == f.origin }) || !s.needsApproval(f.origin, f.host) {
			continue
		}
		out = append(out, f)
	}
	return out
}

// approveWrite applies the trust zones to an action before the action lock.
// A user's action, and an action that submits nothing, pass at once. An
// agent's write that reaches a frame of a read-only origin that the tab does
// not allow waits for the user's answer, without the action lock, so the user
// can still take control. An action that reaches several such origins, such
// as a drag from one site's frame to another's, asks for each in turn. A
// refusal that the action itself would give (an invalid argument, the
// controller, an open dialog) comes first, so no approval asks the user about
// an action that cannot run.
func (s *Session) approveWrite(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest) (writeApproval, error) {
	verb, gated := writeVerb(req)
	if actor.User || !gated {
		return writeApproval{}, nil
	}
	if err := validateAction(req); err != nil {
		return writeApproval{}, err
	}
	s.mu.Lock()
	err := s.checkActorLocked(actor, controllerExempt(req))
	s.mu.Unlock()
	if err != nil {
		return writeApproval{}, err
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return writeApproval{}, err
	}
	p, err := s.page(req.GetTarget().GetPageId())
	if err != nil {
		return writeApproval{}, err
	}
	if err := checkPageGuards(p, req); err != nil {
		return writeApproval{}, err
	}
	reached, err := p.writeFrames(ctx, req)
	if err != nil {
		return writeApproval{}, err
	}
	approval := writeApproval{initialFrames: reached}
	needed := s.unapprovedOrigins(reached)
	if len(needed) == 0 {
		return approval, nil
	}
	summary, err := p.actionSummary(ctx, verb, req)
	if err != nil {
		return approval, err
	}
	for _, f := range needed {
		// An answer to an earlier approval, or to another action's, may have
		// allowed this origin meanwhile.
		if !s.needsApproval(f.origin, f.host) {
			continue
		}
		if err := s.awaitApproval(ctx, actor, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE, f.origin, summary, approvalTimeout(req.GetApprovalTimeoutMs()), true); err != nil {
			return approval, err
		}
		approval.approved = append(approval.approved, f.origin)
	}
	return approval, nil
}

// recheckWrite runs under the action lock. It compares the origin of each
// reached frame in target order, so a drag whose endpoints switch origins
// is a move even though the two origins remain the same.
func (s *Session) recheckWrite(ctx context.Context, w writeApproval, p *Page, req *leapmuxv1.ActOnBrowserRequest) ([]reachedFrame, error) {
	if w.initialFrames == nil {
		return nil, nil
	}
	reached, err := p.writeFrames(ctx, req)
	if err != nil {
		return nil, err
	}
	for i, f := range reached {
		if i >= len(w.initialFrames) || f.origin != w.initialFrames[i].origin {
			return nil, f.movedRefusal()
		}
		if !slices.Contains(w.approved, f.origin) && s.needsApproval(f.origin, f.host) {
			return nil, f.movedRefusal()
		}
	}
	if len(reached) < len(w.initialFrames) {
		f := w.initialFrames[len(reached)]
		if slices.Contains(w.approved, f.origin) {
			return nil, &RefusedError{Message: fmt.Sprintf("the action no longer reaches %s, which the user approved; the action did not run", siteText(f.origin))}
		}
		return nil, &RefusedError{Message: fmt.Sprintf("the action no longer reaches %s; the action did not run", siteText(f.origin))}
	}
	return reached, nil
}

// awaitApproval adds an approval to the state, tells the user, and waits for
// the answer, up to timeout. The approval leaves the state when the user
// answers it, when the caller's context ends, when the timeout passes, when
// the user takes control, and when the tab closes. Only ALLOW_ONCE and
// ALLOW_ORIGIN return nil.
func (s *Session) awaitApproval(ctx context.Context, actor Actor, kind leapmuxv1.BrowserApprovalKind, origin, summary string, timeout time.Duration, requireControl bool) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errSessionClosed
	}
	if err := context.Cause(ctx); err != nil {
		s.mu.Unlock()
		return err
	}
	if !s.agentMayUseLocked(actor.AgentTabID) {
		s.mu.Unlock()
		return &RefusedError{Message: msgOtherAgent}
	}
	if kind == leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_OPEN && s.trust.admitted[actor.AgentTabID] {
		s.mu.Unlock()
		return nil
	}
	if requireControl && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		// A write needs agent control even before it waits for approval.
		s.mu.Unlock()
		return &RefusedError{Message: msgUserTookControl}
	}
	if kind == leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_ORIGIN_WRITE && s.trust.allowed[origin] {
		s.mu.Unlock()
		return nil
	}
	s.trust.issued++
	pending := &pendingApproval{
		approval: &leapmuxv1.BrowserApproval{
			ApprovalId: "approval-" + strconv.Itoa(s.trust.issued),
			Kind:       kind,
			AgentId:    actor.AgentTabID,
			Origin:     origin,
			Summary:    summary,
			TimeUnixMs: s.m.clock.Now().UnixMilli(),
		},
		outcome: make(chan approvalOutcome, 1),
	}
	s.trust.waiting = append(s.trust.waiting, pending)
	s.mu.Unlock()
	timer := s.m.clock.NewTimer(timeout, "browser", "approval")
	defer timer.Stop()
	s.changed()
	if fn := s.m.cfg.OnApproval; fn != nil {
		fn(ctx, s.tabID, cloneApproval(pending.approval))
	}
	// Every end of the wait returns from here, so the notification of an
	// approval that no longer waits goes with it.
	if fn := s.m.cfg.OnApprovalEnded; fn != nil {
		defer fn(s.UserID(), s.tabID, pending.approval.GetApprovalId())
	}

	var outcome approvalOutcome
	select {
	case outcome = <-pending.outcome:
	case <-ctx.Done():
		// A caller that left takes its approval with it, so no later answer
		// runs an action that nobody waits for.
		err := ctx.Err()
		s.withdrawApproval(pending, err)
		return err
	case <-timer.C:
		err := &RefusedError{Message: "no answer within " + strconv.FormatFloat(timeout.Seconds(), 'f', -1, 64) + " s"}
		if !s.withdrawApproval(pending, err) {
			// An answer came at the same moment, and it wins.
			outcome = <-pending.outcome
			break
		}
		return err
	}
	return outcome.refusal()
}

// refusal is the error an agent receives when the approval does not allow its call.
func (outcome approvalOutcome) refusal() error {
	switch {
	case outcome.err != nil:
		return outcome.err
	case outcome.decision == leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY:
		return &RefusedError{Message: msgApprovalDenied}
	default:
		return nil
	}
}

// AdmitAgent applies the agent policy ASK to an agent's call: the agent's
// first call in the session waits for the user's approval of kind OPEN, up to
// timeoutMs, with ActOnBrowserRequest.approval_timeout_ms' default and limit.
// The approval's summary is summary, the waiting call's CLI command, such as
// "snapshot" (ActionVerb, InspectVerb). ALLOW_ONCE and ALLOW_ORIGIN both
// admit the agent while it can use the session. DENY refuses the call, and the
// agent's next call asks again. A user and an admitted agent are never asked.
// requireControl refuses a new wait when the user controls the session.
func (s *Session) AdmitAgent(ctx context.Context, actor Actor, summary string, timeoutMs int32, requireControl bool) error {
	if actor.User {
		return nil
	}
	if strings.TrimSpace(summary) == "" {
		return errors.New("browser: an admission states no call that waits")
	}
	if err := validateApprovalTimeout(timeoutMs); err != nil {
		return err
	}
	return s.awaitApproval(ctx, actor, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_OPEN, "", summary, approvalTimeout(timeoutMs), requireControl)
}

// withdrawApproval takes an approval out of the state, and reports whether it
// still waited.
func (s *Session) withdrawApproval(pending *pendingApproval, err error) bool {
	s.mu.Lock()
	waited := s.resolveApprovalLocked(pending, approvalOutcome{err: err})
	s.mu.Unlock()
	if waited {
		s.changed()
	}
	return waited
}

// AnswerApproval resolves a waiting approval with the user's decision.
// ALLOW_ORIGIN adds the approval's origin to the tab's allowed origins and
// resolves every waiting approval of that origin, since none of them needs
// an answer any more.
func (s *Session) AnswerApproval(approvalID string, decision leapmuxv1.BrowserApprovalDecision) error {
	switch decision {
	case leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE,
		leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN,
		leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY:
	default:
		return &ArgumentError{Message: "the decision must be ALLOW_ONCE, ALLOW_ORIGIN, or DENY"}
	}
	if approvalID == "" {
		return &ArgumentError{Message: "approval_id is required"}
	}
	s.mu.Lock()
	pending := s.trust.find(approvalID)
	if pending == nil {
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("no approval %s waits: it was answered, withdrawn, or timed out", approvalID)}
	}
	origin := pending.approval.GetOrigin()
	kind := pending.approval.GetKind()
	agentID := pending.approval.GetAgentId()
	var matches func(*leapmuxv1.BrowserApproval) bool
	if decision != leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_DENY {
		switch {
		case kind == leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_OPEN:
			// Both Allow answers admit the agent for the session and answer
			// its other OPEN approvals. Admission and insertion use one lock.
			if s.trust.admitted == nil {
				s.trust.admitted = map[string]bool{}
			}
			s.trust.admitted[agentID] = true
			matches = func(approval *leapmuxv1.BrowserApproval) bool {
				return approval.GetKind() == kind && approval.GetAgentId() == agentID
			}
		case decision == leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ORIGIN:
			if origin == "" {
				s.mu.Unlock()
				return &ArgumentError{Message: "this approval has no site to allow; answer ALLOW_ONCE or DENY"}
			}
			if s.trust.allowed == nil {
				s.trust.allowed = map[string]bool{}
			}
			s.trust.allowed[origin] = true
			matches = func(approval *leapmuxv1.BrowserApproval) bool {
				return approval.GetKind() == kind && approval.GetOrigin() == origin
			}
		}
	}
	outcome := approvalOutcome{decision: decision}
	s.resolveApprovalLocked(pending, outcome)
	if matches != nil {
		for _, other := range slices.Clone(s.trust.waiting) {
			if matches(other.approval) {
				s.resolveApprovalLocked(other, outcome)
			}
		}
	}
	s.mu.Unlock()
	s.changed()
	return nil
}

// find returns the waiting approval with an id; nil when none waits.
func (t *trustState) find(approvalID string) *pendingApproval {
	for _, pending := range t.waiting {
		if pending.approval.GetApprovalId() == approvalID {
			return pending
		}
	}
	return nil
}

// removeLocked takes an approval out of the waiting list, and reports whether
// it was there.
func (t *trustState) removeLocked(pending *pendingApproval) bool {
	for i, p := range t.waiting {
		if p == pending {
			t.waiting = append(t.waiting[:i], t.waiting[i+1:]...)
			return true
		}
	}
	return false
}

// resolveApprovalLocked logs and sends the outcome of an approval once,
// before its waiting caller can resume.
func (s *Session) resolveApprovalLocked(pending *pendingApproval, outcome approvalOutcome) bool {
	if !s.trust.removeLocked(pending) {
		return false
	}
	s.logApprovalLocked(pending.approval, outcome)
	pending.outcome <- outcome
	return true
}

// withdrawAllApprovalsLocked ends every waiting approval with err.
func (s *Session) withdrawAllApprovalsLocked(err error) {
	for len(s.trust.waiting) > 0 {
		s.resolveApprovalLocked(s.trust.waiting[0], approvalOutcome{err: err})
	}
}

// approvalsLocked copies the waiting approvals for the state, oldest first.
func (t *trustState) approvalsLocked() []*leapmuxv1.BrowserApproval {
	if len(t.waiting) == 0 {
		return nil
	}
	out := make([]*leapmuxv1.BrowserApproval, 0, len(t.waiting))
	for _, pending := range t.waiting {
		out = append(out, cloneApproval(pending.approval))
	}
	return out
}

func cloneApproval(a *leapmuxv1.BrowserApproval) *leapmuxv1.BrowserApproval {
	return &leapmuxv1.BrowserApproval{
		ApprovalId: a.GetApprovalId(),
		Kind:       a.GetKind(),
		AgentId:    a.GetAgentId(),
		Origin:     a.GetOrigin(),
		Summary:    a.GetSummary(),
		TimeUnixMs: a.GetTimeUnixMs(),
	}
}

// actionSummary says what an approval lets run: the verb and the element's
// role and name, such as `click button "Sign in"`.
func (p *Page) actionSummary(ctx context.Context, verb string, req *leapmuxv1.ActOnBrowserRequest) (string, error) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		from, err := p.locatorLabel(ctx, a.Drag.GetFrom())
		if err != nil {
			return "", err
		}
		to, err := p.locatorLabel(ctx, a.Drag.GetTo())
		if err != nil {
			return "", err
		}
		return verb + " " + from + " to " + to, nil
	case *leapmuxv1.ActOnBrowserRequest_Press:
		target, err := p.locatorLabel(ctx, a.Press.GetLocator())
		if err != nil {
			return "", err
		}
		return verb + " " + strconv.Quote(capUTF8(a.Press.GetKeys(), maxSummaryLabelBytes)) + " on " + target, nil
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		expression := strconv.Quote(capUTF8(strings.TrimSpace(a.Eval.GetExpression()), maxSummaryLabelBytes))
		if a.Eval.GetElement().GetLocator() == nil {
			return verb + " " + expression, nil
		}
		target, err := p.locatorLabel(ctx, a.Eval.GetElement())
		if err != nil {
			return "", err
		}
		return verb + " " + expression + " on " + target, nil
	}
	var loc *leapmuxv1.BrowserLocator
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Click:
		loc = a.Click.GetLocator()
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		loc = a.Fill.GetLocator()
	case *leapmuxv1.ActOnBrowserRequest_Type:
		loc = a.Type.GetLocator()
	case *leapmuxv1.ActOnBrowserRequest_Select:
		loc = a.Select.GetLocator()
	case *leapmuxv1.ActOnBrowserRequest_Check:
		loc = a.Check.GetLocator()
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		loc = a.Upload.GetLocator()
	}
	target, err := p.locatorLabel(ctx, loc)
	if err != nil {
		return "", err
	}
	return verb + " " + target, nil
}

// locatorLabel is the role and name of the element that a locator gives, or
// "the focused element" for an absent locator.
func (p *Page) locatorLabel(ctx context.Context, loc *leapmuxv1.BrowserLocator) (string, error) {
	if loc.GetLocator() == nil {
		return "the focused element", nil
	}
	e, err := p.resolveElement(ctx, loc)
	if err != nil {
		return "", err
	}
	return e.label(ctx), nil
}

// label is an element's role and name, such as `button "Sign in"`. An
// element that the accessibility tree ignores reads as its tag, id, classes,
// and text.
func (e *element) label(ctx context.Context) string {
	var ax accessibility.GetPartialAXTreeResult
	if err := e.p.callOn(ctx, e.sessionID, accessibility.CommandGetPartialAXTree, &accessibility.GetPartialAXTreeParams{ObjectID: e.objectID, FetchRelatives: ptr(false)}, &ax); err == nil {
		for _, n := range ax.Nodes {
			role := strings.ToLower(axText(n.Role))
			if n.Ignored || role == "" || role == "generic" || role == "none" {
				continue
			}
			if name := strings.TrimSpace(axText(n.Name)); name != "" {
				return role + " " + strconv.Quote(capUTF8(name, maxSummaryLabelBytes))
			}
			return role
		}
	}
	var described string
	if err := e.callOn(ctx, describeFn, &described); err == nil && described != "" {
		return described
	}
	return "an element"
}
