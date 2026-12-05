package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	goruntime "runtime"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	cdpdom "github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/input"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/cdproto/target"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	cdpconn "github.com/leapmux/leapmux/internal/worker/browser/cdp"
)

const (
	// actionabilityTimeout limits the retries of a pointer action's checks,
	// and actionabilityInterval spaces them.
	actionabilityTimeout  = 5 * time.Second
	actionabilityInterval = 100 * time.Millisecond
	// stableBoxDelay separates the two reads of an element's box that must
	// agree before a pointer action. Animation frames are not used: Windows
	// runs them at 1 fps in a minimized window that no viewer watches.
	stableBoxDelay = 50 * time.Millisecond
	// navigationTimeout limits the wait for DOMContentLoaded after a
	// navigation.
	navigationTimeout = 30 * time.Second
	// evalTimeout limits an eval's script.
	evalTimeout = 10 * time.Second
	// maxEvalJSON caps the JSON of an eval's result.
	maxEvalJSON = 64 << 10
	// maxTypeDelay is the longest pause between two typed keys.
	maxTypeDelay = 1000
	// dragSteps is the number of moves between a drag's press and release.
	dragSteps = 5
)

// ActionOptions observes the point where Chromium may receive staged paths.
type ActionOptions struct {
	BeforeUploadDispatch func()
}

// Actor is the caller of a session method: the user, or an agent that its
// tab identifies.
type Actor struct {
	User bool
	// ScopedAccount identifies a direct account client with limited authority.
	ScopedAccount bool
	// AgentTabID is the agent's SourceTabID; empty for an agent with no tab,
	// which owns no browser tab and is bound to none.
	AgentTabID string
}

func (a Actor) UsesAccountTabs() bool { return a.User || a.ScopedAccount }

// CallerKey is the actor's read-cursor key in the console and network rings.
func (a Actor) CallerKey() string {
	if a.User {
		return UserCaller
	}
	if a.ScopedAccount {
		return "scoped-account"
	}
	return "agent:" + a.AgentTabID
}

// The refusals of the controller and the ownership rules.
const (
	msgOtherAgent      = "this browser tab belongs to another agent; ask the user to bind it to you"
	msgUserControls    = "the user controls this browser tab; wait with `leapmux browser wait --agent-control`"
	msgTakeControl     = "take control first"
	msgUserTookControl = "the user took control"
)

// errUserTookControl is the cause that cancels an agent's action when the
// user takes control.
var errUserTookControl = errors.New(msgUserTookControl)

// RefusedError is an action or a call that the session refuses without
// running it: the controller, the ownership, an open dialog, or the URL
// check.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string { return e.Message }

// ForbiddenError is an action that only the user may run, which an agent
// asked for. Unlike a RefusedError, no state of the tab lets it run.
type ForbiddenError struct{ Message string }

func (e *ForbiddenError) Error() string { return e.Message }

// msgWindowUserOnly is the refusal of an agent's window action.
const msgWindowUserOnly = "only the user can show the browser window"

// CheckActionActor refuses an action that the actor may never run, whatever
// the tab and its controller: an agent's window action. Act checks it first,
// and the service checks it before it resolves the tab, so an agent's window
// action never waits for the user's admission.
func CheckActionActor(actor Actor, req *leapmuxv1.ActOnBrowserRequest) error {
	if _, window := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Window); window && !actor.User {
		return &ForbiddenError{Message: msgWindowUserOnly}
	}
	return nil
}

// ActionError is an action that ran and failed: an element that is covered
// or disabled, a navigation that failed, or a script that threw.
type ActionError struct{ Message string }

func (e *ActionError) Error() string { return e.Message }

// AgentMayUse reports whether an agent's tab owns the session or is bound to
// it. An empty tab id matches no session, and an empty owner or binding
// matches no agent.
func (s *Session) AgentMayUse(agentTabID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.agentMayUseLocked(agentTabID)
}

func (s *Session) agentMayUseLocked(agentTabID string) bool {
	return agentTabID != "" && (agentTabID == s.key.OwnerTabID || agentTabID == s.key.BoundAgentID)
}

// checkActorLocked applies the ownership and the controller rules. exempt
// skips the controller rule, for an action that either side may run.
func (s *Session) checkActorLocked(actor Actor, exempt bool) error {
	if actor.UsesAccountTabs() {
		if !exempt && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
			return &RefusedError{Message: msgTakeControl}
		}
		return nil
	}
	if !s.agentMayUseLocked(actor.AgentTabID) {
		return &RefusedError{Message: msgOtherAgent}
	}
	if !exempt && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return &RefusedError{Message: msgUserControls}
	}
	return nil
}

// controllerExempt reports whether an action runs under either controller:
// `record`, so a user may record an agent's work and an agent may record its
// own.
func controllerExempt(req *leapmuxv1.ActOnBrowserRequest) bool {
	_, record := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Record)
	return record
}

// Act runs one action under the session's action lock. An agent's write on a
// read-only origin first waits for the user's approval, before the lock
// (trust.go). It checks the actor under the lock; an agent's action runs on a
// context that the user's taking control ends, and it then fails with "the
// user took control". The activity log records each agent's action with the
// outcome that Act returns, a refused approval included.
//
// The window action is the user's alone, and it changes no page, so it runs
// under either controller and takes no action lock: showing the window never
// waits for an agent's action (window.go).
func (s *Session) Act(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest, options ActionOptions) (resp *leapmuxv1.ActOnBrowserResponse, err error) {
	activity := s.beginActivity(actor, req)
	defer func() { s.finishActivity(activity, err) }()
	if err := CheckActionActor(actor, req); err != nil {
		return nil, err
	}
	if window, ok := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Window); ok {
		if err := validateAction(req); err != nil {
			return nil, err
		}
		return s.windowAction(ctx, req.GetTarget().GetPageId(), window.Window.GetOperation())
	}
	approval, err := s.approveWrite(ctx, actor, req)
	recordActivityFrameOrigins(activity, approval.initialFrames)
	if err != nil {
		return nil, err
	}
	s.actionMu.Lock()
	defer s.actionMu.Unlock()
	s.mu.Lock()
	if err := context.Cause(ctx); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if err := s.checkActorLocked(actor, controllerExempt(req)); err != nil {
		s.mu.Unlock()
		return nil, err
	}
	actx := ctx
	if !actor.User {
		var cancel context.CancelCauseFunc
		actx, cancel = context.WithCancelCause(ctx)
		s.agentCancel = cancel
		defer func() {
			s.mu.Lock()
			s.agentCancel = nil
			cause := context.Cause(actx)
			s.mu.Unlock()
			cancel(nil)
			if errors.Is(cause, errUserTookControl) {
				resp, err = nil, &RefusedError{Message: msgUserTookControl}
			}
		}()
	}
	s.mu.Unlock()
	return s.act(actx, actor, req, approval, activity, options)
}

func (s *Session) act(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest, approval writeApproval, activity *leapmuxv1.BrowserActivityEntry, options ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
	if record, ok := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Record); ok {
		// A recording acts on the session, not on a page: an open dialog or
		// an expected URL does not stop it.
		return s.record(ctx, actor, record.Record)
	}
	if err := validateAction(req); err != nil {
		return nil, err
	}
	if h, ok := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Handoff); ok {
		// A control change: it needs no page (handoff.go).
		return s.handOff(ctx, actor, h.Handoff)
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, err
	}
	if opened, ok, err := s.openFirstPage(ctx, req); ok {
		return opened, err
	}
	p, err := s.pageForAction(req)
	if err != nil {
		return nil, err
	}
	if err := checkPageGuards(p, req); err != nil {
		return nil, err
	}
	frames, err := s.recheckWrite(ctx, approval, p, req)
	if err != nil {
		return nil, err
	}
	if len(frames) > 0 {
		recordActivityFrameOrigins(activity, frames)
	} else if activity != nil {
		if _, navigates := activityNavigationURL(req); !navigates {
			activity.Origin = urlOrigin(p.URL())
		}
	}
	mark := p.markEffects()
	evalJSON, err := s.runAction(ctx, actor, p, req, approval, options)
	// errDialogOpen here means that the action opened a dialog, since the
	// check above refused a page that had one: the action ran, and its
	// effects report the dialog.
	if err != nil && !errors.Is(err, errDialogOpen) {
		return nil, err
	}
	effects := s.settleEffects(ctx, p, mark)
	return &leapmuxv1.ActOnBrowserResponse{Target: s.targetInfo(p), Effects: effects, EvalJson: evalJSON}, nil
}

// pageForAction lets the user select an initializing popup and answer its
// dialog. Other actions need a page whose setup is complete.
func (s *Session) pageForAction(req *leapmuxv1.ActOnBrowserRequest) (*Page, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.resolvePageLocked(req.GetTarget().GetPageId())
	if err != nil || s.pages[p.id] == p {
		return p, err
	}
	switch action := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_Dialog:
		return p, nil
	case *leapmuxv1.ActOnBrowserRequest_Page:
		if action.Page.GetOperation() == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT {
			return p, nil
		}
	}
	return nil, errPagePreparing
}

// openFirstPage runs `page new` on an open session that has no page, which a
// last page that went away leaves when its reopen did not open another one
// (reopenLastPage). The action has no page to guard then, and the new page
// becomes the active one. ok is false for every other request, which act
// runs on its page.
func (s *Session) openFirstPage(ctx context.Context, req *leapmuxv1.ActOnBrowserRequest) (*leapmuxv1.ActOnBrowserResponse, bool, error) {
	a, isPage := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Page)
	if !isPage || a.Page.GetOperation() != leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW ||
		req.GetTarget().GetPageId() != "" || req.GetExpectUrlPrefix() != "" {
		return nil, false, nil
	}
	s.mu.Lock()
	empty := len(s.pages) == 0
	s.mu.Unlock()
	if !empty {
		return nil, false, nil
	}
	p, err := s.openPage(ctx, a.Page.GetUrl(), true)
	if err != nil {
		return nil, true, err
	}
	return &leapmuxv1.ActOnBrowserResponse{Target: s.targetInfo(p), Effects: &leapmuxv1.BrowserEffects{OpenedPageIds: []string{p.id}}}, true, nil
}

// checkPageGuards refuses an action that its page cannot take now: a page
// with an open JavaScript dialog takes nothing but the dialog's answer, and a
// page whose URL does not start with the request's expected prefix takes
// nothing.
func checkPageGuards(p *Page, req *leapmuxv1.ActOnBrowserRequest) error {
	if _, answering := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Dialog); !answering {
		if d := p.Dialog(); d != nil {
			return &RefusedError{Message: fmt.Sprintf("a JavaScript %s is open on the page: %q; answer it with `leapmux browser dialog accept` or `leapmux browser dialog dismiss`", dialogNoun(d.GetKind()), d.GetMessage())}
		}
	}
	if prefix := req.GetExpectUrlPrefix(); prefix != "" {
		if url := p.URL(); !strings.HasPrefix(url, prefix) {
			return &RefusedError{Message: fmt.Sprintf("the page is at %s, which does not start with %s; the action did not run", url, prefix)}
		}
	}
	return nil
}

func dialogNoun(kind leapmuxv1.BrowserDialogKind) string {
	switch kind {
	case leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_ALERT:
		return "alert"
	case leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_CONFIRM:
		return "confirm dialog"
	case leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_PROMPT:
		return "prompt"
	case leapmuxv1.BrowserDialogKind_BROWSER_DIALOG_KIND_BEFORE_UNLOAD:
		return "leave-page dialog"
	default:
		return "dialog"
	}
}

// targetInfo is the tab and the page that a call resolved to, with the URL and
// the title that the page has now.
func (s *Session) targetInfo(p *Page) *leapmuxv1.BrowserTargetInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserTargetInfo{TabId: s.tabID, PageId: p.id, Url: p.url, Title: p.title}
}

// URL is the page's current URL.
func (p *Page) URL() string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.url
}

// validateAction checks the arguments that need no page, so an invalid
// request fails before anything moves.
func validateAction(req *leapmuxv1.ActOnBrowserRequest) error {
	if err := validateApprovalTimeout(req.GetApprovalTimeoutMs()); err != nil {
		return err
	}
	switch a := req.GetAction().(type) {
	case nil:
		return &ArgumentError{Message: "the request has no action"}
	case *leapmuxv1.ActOnBrowserRequest_NavigateUrl:
		return argumentURL(a.NavigateUrl)
	case *leapmuxv1.ActOnBrowserRequest_Type:
		if d := a.Type.GetDelayMs(); d < 0 || d > maxTypeDelay {
			return &ArgumentError{Message: fmt.Sprintf("delay_ms must be between 0 and %d", maxTypeDelay)}
		}
	case *leapmuxv1.ActOnBrowserRequest_Page:
		if a.Page.GetOperation() == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW && a.Page.GetUrl() != "" {
			return argumentURL(a.Page.GetUrl())
		}
	case *leapmuxv1.ActOnBrowserRequest_Viewport:
		return validateViewport(a.Viewport)
	case *leapmuxv1.ActOnBrowserRequest_History:
		if a.History == leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_UNSPECIFIED {
			return &ArgumentError{Message: "the history step is missing: back, forward, reload, or stop"}
		}
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		if strings.TrimSpace(a.Eval.GetExpression()) == "" {
			return &ArgumentError{Message: "the expression to evaluate is empty"}
		}
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		if len(a.Upload.GetPaths()) == 0 {
			return &ArgumentError{Message: "the upload has no file"}
		}
	case *leapmuxv1.ActOnBrowserRequest_Select:
		if len(a.Select.GetValues()) == 0 {
			return &ArgumentError{Message: "select needs at least one value"}
		}
	case *leapmuxv1.ActOnBrowserRequest_Handoff:
		return validateHandoff(a.Handoff)
	case *leapmuxv1.ActOnBrowserRequest_Window:
		if a.Window.GetOperation() == leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_UNSPECIFIED {
			return &ArgumentError{Message: "the window operation is missing: show or hide"}
		}
	}
	return nil
}

// argumentURL applies the URL rule to a URL that a caller gave.
func argumentURL(url string) error {
	if err := URLAllowed(url); err != nil {
		return &ArgumentError{Message: err.Error()}
	}
	return nil
}

func validateViewport(v *leapmuxv1.BrowserViewport) error {
	if v.GetWidth() < contracts.BrowserViewportMinSizePx || v.GetWidth() > contracts.BrowserViewportMaxSizePx || v.GetHeight() < contracts.BrowserViewportMinSizePx || v.GetHeight() > contracts.BrowserViewportMaxSizePx {
		return &ArgumentError{Message: fmt.Sprintf("the viewport must be between %d and %d CSS px on each side", contracts.BrowserViewportMinSizePx, contracts.BrowserViewportMaxSizePx)}
	}
	if scale := v.GetDeviceScaleFactor(); scale != 0 && (scale < 1 || scale > contracts.BrowserViewportMaxDeviceScaleFactor) {
		return &ArgumentError{Message: fmt.Sprintf("the device scale factor must be between 1 and %d", contracts.BrowserViewportMaxDeviceScaleFactor)}
	}
	return nil
}

// runAction runs the action itself and returns an eval's JSON. The actor
// and approval determine whether the focused document may receive input.
func (s *Session) runAction(ctx context.Context, actor Actor, p *Page, req *leapmuxv1.ActOnBrowserRequest, approval writeApproval, options ActionOptions) (string, error) {
	switch a := req.GetAction().(type) {
	case *leapmuxv1.ActOnBrowserRequest_NavigateUrl:
		return "", p.navigateAndWait(ctx, a.NavigateUrl, "DOMContentLoaded")
	case *leapmuxv1.ActOnBrowserRequest_History:
		return "", p.history(ctx, a.History)
	case *leapmuxv1.ActOnBrowserRequest_Click:
		return "", p.pointer(ctx, a.Click, true)
	case *leapmuxv1.ActOnBrowserRequest_Hover:
		return "", p.pointer(ctx, a.Hover, false)
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return "", p.fill(ctx, actor, approval, a.Fill)
	case *leapmuxv1.ActOnBrowserRequest_Type:
		return "", p.typeText(ctx, actor, approval, a.Type)
	case *leapmuxv1.ActOnBrowserRequest_Press:
		return "", p.press(ctx, actor, approval, a.Press)
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return "", p.selectOptions(ctx, a.Select)
	case *leapmuxv1.ActOnBrowserRequest_Check:
		return "", p.check(ctx, a.Check)
	case *leapmuxv1.ActOnBrowserRequest_Scroll:
		return "", p.scroll(ctx, a.Scroll)
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		return "", p.drag(ctx, a.Drag)
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return "", p.upload(ctx, a.Upload, options.BeforeUploadDispatch)
	case *leapmuxv1.ActOnBrowserRequest_Dialog:
		return "", p.answerDialog(ctx, a.Dialog)
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		return p.eval(ctx, a.Eval)
	case *leapmuxv1.ActOnBrowserRequest_Page:
		return "", s.pageAction(ctx, a.Page)
	case *leapmuxv1.ActOnBrowserRequest_Viewport:
		return "", s.setViewport(ctx, a.Viewport)
	case *leapmuxv1.ActOnBrowserRequest_SelectPopup:
		return "", s.answerSelectPopup(ctx, a.SelectPopup)
	default:
		return "", &ArgumentError{Message: fmt.Sprintf("the action %T is not supported", a)}
	}
}

// ---- Elements ---------------------------------------------------------------

// element is a DOM element that an action resolved, in the frame whose CDP
// session holds it.
type element struct {
	p         *Page
	sessionID string
	objectID  runtime.RemoteObjectID
	// frameID is the frame whose document holds the element, as the browser
	// reported it: the ref's frame, the main frame of a selector's document,
	// or the frame of the node at a point. The trust zones read its origin.
	// Empty where no caller needs it.
	frameID cdp.FrameID
	// offsetX and offsetY place the element's frame in the page viewport:
	// zero for the page's own frames, and the iframe's content box for an
	// element of an out-of-process iframe, whose session reports positions
	// in its own viewport.
	offsetX, offsetY float64
}

// point is a position in CSS px of the page viewport.
type point struct{ x, y float64 }

// resolve finds the element or the point that a locator gives.
func (p *Page) resolve(ctx context.Context, loc *leapmuxv1.BrowserLocator) (*element, *point, error) {
	switch l := loc.GetLocator().(type) {
	case *leapmuxv1.BrowserLocator_Ref:
		e, err := p.resolveRef(ctx, l.Ref)
		return e, nil, err
	case *leapmuxv1.BrowserLocator_Selector:
		e, err := p.resolveSelector(ctx, l.Selector)
		return e, nil, err
	case *leapmuxv1.BrowserLocator_Point:
		return nil, &point{l.Point.GetX(), l.Point.GetY()}, nil
	default:
		return nil, nil, &ArgumentError{Message: "the action needs an element: a ref, --selector, or --at x,y"}
	}
}

// resolveElement resolves a locator that must give an element.
func (p *Page) resolveElement(ctx context.Context, loc *leapmuxv1.BrowserLocator) (*element, error) {
	e, pt, err := p.resolve(ctx, loc)
	if err != nil {
		return nil, err
	}
	if pt != nil {
		return p.elementAt(ctx, *pt)
	}
	return e, nil
}

func (p *Page) resolveRef(ctx context.Context, ref string) (*element, error) {
	node, err := p.s.refs.Resolve(ref)
	if err != nil {
		return nil, err
	}
	if node.PageID != p.id {
		return nil, &NotFoundError{Message: fmt.Sprintf("%s is on page %s, not on page %s", strings.TrimPrefix(ref, "@"), node.PageID, p.id)}
	}
	var resolved cdpdom.ResolveNodeResult
	if err := p.callOn(ctx, node.SessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: node.BackendNodeID}, &resolved); err != nil || resolved.Object == nil || resolved.Object.ObjectID == "" {
		return nil, fmt.Errorf("%s: %w", strings.TrimPrefix(ref, "@"), ErrStaleRef)
	}
	e := &element{p: p, sessionID: node.SessionID, objectID: resolved.Object.ObjectID, frameID: node.FrameID}
	if node.SessionID != p.sessionID {
		e.offsetX, e.offsetY = p.frameOffset(ctx, node.FrameID)
	}
	return e, nil
}

// frameOffset is the top left of an iframe's content box in the page
// viewport.
func (p *Page) frameOffset(ctx context.Context, frameID cdp.FrameID) (float64, float64) {
	var owner cdpdom.GetFrameOwnerResult
	if err := p.call(ctx, cdpdom.CommandGetFrameOwner, &cdpdom.GetFrameOwnerParams{FrameID: frameID}, &owner); err != nil {
		return 0, 0
	}
	var box cdpdom.GetBoxModelResult
	if err := p.call(ctx, cdpdom.CommandGetBoxModel, &cdpdom.GetBoxModelParams{BackendNodeID: owner.BackendNodeID}, &box); err != nil || box.Model == nil || len(box.Model.Content) < 2 {
		return 0, 0
	}
	return box.Model.Content[0], box.Model.Content[1]
}

func (p *Page) resolveSelector(ctx context.Context, selector string) (*element, error) {
	quoted, _ := json.Marshal(selector)
	var result runtime.EvaluateResult
	if err := p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{Expression: "document.querySelector(" + string(quoted) + ")"}, &result); err != nil {
		return nil, err
	}
	if result.ExceptionDetails != nil {
		return nil, &ArgumentError{Message: fmt.Sprintf("the selector %s is not valid: %s", selector, exceptionText(result.ExceptionDetails))}
	}
	if result.Result == nil || result.Result.ObjectID == "" {
		return nil, &NotFoundError{Message: fmt.Sprintf("no element of the page matches the selector %s", selector)}
	}
	// document.querySelector searches the main frame's document, and a
	// document of another origin is out of its reach.
	return &element{p: p, sessionID: p.sessionID, objectID: result.Result.ObjectID, frameID: p.mainFrame()}, nil
}

// mainFrame is the page's main frame, as the page's events recorded it.
func (p *Page) mainFrame() cdp.FrameID {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.mainFrameID
}

// elementAt is the element at a point of the page viewport: the node that
// the browser's hit test finds there, through the frames of the page's own
// process. Over an out-of-process iframe it is the iframe element itself.
func (p *Page) elementAt(ctx context.Context, pt point) (*element, error) {
	var hit cdpdom.GetNodeForLocationResult
	if err := p.call(ctx, cdpdom.CommandGetNodeForLocation, &cdpdom.GetNodeForLocationParams{X: int64(pt.x), Y: int64(pt.y), IncludeUserAgentShadowDOM: ptr(true)}, &hit); err != nil {
		return nil, &NotFoundError{Message: fmt.Sprintf("no element is at %g,%g", pt.x, pt.y)}
	}
	var resolved cdpdom.ResolveNodeResult
	if err := p.call(ctx, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: hit.BackendNodeID}, &resolved); err != nil || resolved.Object == nil {
		return nil, &NotFoundError{Message: fmt.Sprintf("no element is at %g,%g", pt.x, pt.y)}
	}
	return &element{p: p, sessionID: p.sessionID, objectID: resolved.Object.ObjectID, frameID: hit.FrameID}, nil
}

// callOn runs a function with the element as `this` and decodes its JSON
// result into out.
func (e *element) callOn(ctx context.Context, fn string, out any, args ...*runtime.CallArgument) error {
	var result runtime.CallFunctionOnResult
	if err := e.p.callOn(ctx, e.sessionID, runtime.CommandCallFunctionOn, &runtime.CallFunctionOnParams{
		FunctionDeclaration: fn,
		ObjectID:            e.objectID,
		Arguments:           args,
		ReturnByValue:       ptr(true),
		AwaitPromise:        ptr(true),
	}, &result); err != nil {
		return err
	}
	if result.ExceptionDetails != nil {
		return &ActionError{Message: exceptionText(result.ExceptionDetails)}
	}
	if out == nil || result.Result == nil || len(result.Result.Value) == 0 {
		return nil
	}
	return json.Unmarshal(result.Result.Value, out)
}

func jsonArg(v any) *runtime.CallArgument {
	raw, _ := json.Marshal(v)
	return &runtime.CallArgument{Value: raw}
}

// box is the bounding box of the element's content quads, in the page
// viewport.
func (e *element) box(ctx context.Context) (*leapmuxv1.BrowserRect, error) {
	var quads cdpdom.GetContentQuadsResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandGetContentQuads, &cdpdom.GetContentQuadsParams{ObjectID: e.objectID}, &quads); err != nil || len(quads.Quads) == 0 {
		return nil, nil
	}
	minX, minY, maxX, maxY := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	for _, quad := range quads.Quads {
		for i := 0; i+1 < len(quad); i += 2 {
			minX, maxX = math.Min(minX, quad[i]), math.Max(maxX, quad[i])
			minY, maxY = math.Min(minY, quad[i+1]), math.Max(maxY, quad[i+1])
		}
	}
	if maxX-minX < 1 || maxY-minY < 1 {
		return nil, nil
	}
	return &leapmuxv1.BrowserRect{X: minX + e.offsetX, Y: minY + e.offsetY, Width: maxX - minX, Height: maxY - minY}, nil
}

func sameBox(a, b *leapmuxv1.BrowserRect) bool {
	const tolerance = 0.5
	return math.Abs(a.GetX()-b.GetX()) < tolerance && math.Abs(a.GetY()-b.GetY()) < tolerance &&
		math.Abs(a.GetWidth()-b.GetWidth()) < tolerance && math.Abs(a.GetHeight()-b.GetHeight()) < tolerance
}

// scrollIntoView scrolls the element into the viewport, and reports an
// element that has no layout box.
func (e *element) scrollIntoView(ctx context.Context) error {
	err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandScrollIntoViewIfNeeded, &cdpdom.ScrollIntoViewIfNeededParams{ObjectID: e.objectID}, nil)
	var browserErr *cdpconn.Error
	if errors.As(err, &browserErr) {
		// Chromium answers "Node does not have a layout object" for an
		// element that display:none or a detached tree hides.
		return &ActionError{Message: "the element is not rendered: it has no layout box"}
	}
	return err
}

// containsFn reports whether the argument is the element or inside it,
// across shadow roots.
const containsFn = `function(n) {
	for (let x = n; x; x = x.parentNode || x.host) {
		if (x === this) return true;
	}
	return false;
}`

// disabledFn reports whether the element is disabled, by its own state, a
// disabled fieldset, or aria-disabled.
const disabledFn = `function() {
	if (this.nodeType !== 1) return false;
	if (this.matches(':disabled')) return true;
	const aria = this.closest('[aria-disabled]');
	return !!aria && aria.getAttribute('aria-disabled') === 'true';
}`

// describeFn names a node for a message: its tag, id, classes, and the start
// of its text.
const describeFn = `function() {
	const e = this.nodeType === 1 ? this : this.parentElement;
	if (!e) return 'a text node';
	let s = '<' + e.tagName.toLowerCase();
	if (e.id) s += ' id="' + e.id + '"';
	if (typeof e.className === 'string' && e.className.trim()) s += ' class="' + e.className.trim() + '"';
	s += '>';
	const text = (e.innerText || '').trim().replace(/\s+/g, ' ').slice(0, 40);
	return text ? s + ' "' + text + '"' : s;
}`

// actionablePoint runs the checks of a pointer action and returns the point
// to act at: the element scrolled into view, a box that holds still across
// two reads 50 ms apart, the element itself at its center, and not
// disabled. It retries every 100 ms for up to 5 s, and its error names the
// last failed check.
func (e *element) actionablePoint(ctx context.Context) (point, error) {
	clock := e.p.s.m.clock
	deadline := clock.Now().Add(actionabilityTimeout)
	var last string
	for {
		pt, reason, err := e.checkActionable(ctx)
		if err != nil {
			return point{}, err
		}
		if reason == "" {
			return pt, nil
		}
		last = reason
		if !clock.Now().Before(deadline) {
			return point{}, &ActionError{Message: "the element is not actionable: " + last}
		}
		if err := sleep(ctx, clock, actionabilityInterval, "browser", "actionability"); err != nil {
			return point{}, err
		}
	}
}

// checkActionable runs one round of the checks. A failed check returns its
// reason; err is for a failure that a retry cannot fix.
func (e *element) checkActionable(ctx context.Context) (point, string, error) {
	if err := e.scrollIntoView(ctx); err != nil {
		var action *ActionError
		if errors.As(err, &action) {
			return point{}, "it is not rendered", nil
		}
		return point{}, "", err
	}
	first, err := e.box(ctx)
	if err != nil {
		return point{}, "", err
	}
	if first == nil {
		return point{}, "it has no size", nil
	}
	if err := sleep(ctx, e.p.s.m.clock, stableBoxDelay, "browser", "stable-box"); err != nil {
		return point{}, "", err
	}
	second, err := e.box(ctx)
	if err != nil {
		return point{}, "", err
	}
	if second == nil {
		return point{}, "it has no size", nil
	}
	if !sameBox(first, second) {
		return point{}, "it is still moving", nil
	}
	var disabled bool
	if err := e.callOn(ctx, disabledFn, &disabled); err != nil {
		return point{}, "", err
	}
	if disabled {
		return point{}, "it is disabled", nil
	}
	center := point{second.GetX() + second.GetWidth()/2, second.GetY() + second.GetHeight()/2}
	covering, err := e.coveringNode(ctx, point{center.x - e.offsetX, center.y - e.offsetY})
	if err != nil {
		return point{}, "", err
	}
	if covering != "" {
		return point{}, "it is covered by " + covering, nil
	}
	return center, "", nil
}

// coveringNode hit-tests a point of the element's own frame, and names the
// node there when it is not the element or inside it.
func (e *element) coveringNode(ctx context.Context, local point) (string, error) {
	var hit cdpdom.GetNodeForLocationResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandGetNodeForLocation, &cdpdom.GetNodeForLocationParams{
		X: int64(math.Round(local.x)), Y: int64(math.Round(local.y)), IncludeUserAgentShadowDOM: ptr(true),
	}, &hit); err != nil {
		return "something outside the page", nil
	}
	var resolved cdpdom.ResolveNodeResult
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandResolveNode, &cdpdom.ResolveNodeParams{BackendNodeID: hit.BackendNodeID}, &resolved); err != nil || resolved.Object == nil {
		return "", err
	}
	var inside bool
	if err := e.callOn(ctx, containsFn, &inside, &runtime.CallArgument{ObjectID: resolved.Object.ObjectID}); err != nil {
		return "", err
	}
	if inside {
		return "", nil
	}
	cover := &element{p: e.p, sessionID: e.sessionID, objectID: resolved.Object.ObjectID}
	var name string
	if err := cover.callOn(ctx, describeFn, &name); err != nil {
		return "another element", nil
	}
	return name, nil
}

// focus scrolls the element into view and focuses it.
func (e *element) focus(ctx context.Context) error {
	if err := e.scrollIntoView(ctx); err != nil {
		return err
	}
	if err := e.p.callOn(ctx, e.sessionID, cdpdom.CommandFocus, &cdpdom.FocusParams{ObjectID: e.objectID}, nil); err != nil {
		return &ActionError{Message: "the element cannot take the focus"}
	}
	return nil
}

// ---- Input ------------------------------------------------------------------

func mouseButton(b leapmuxv1.BrowserMouseButton) (input.MouseButton, int64) {
	switch b {
	case leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_RIGHT:
		return input.MouseButtonRight, 2
	case leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_MIDDLE:
		return input.MouseButtonMiddle, 4
	case leapmuxv1.BrowserMouseButton_BROWSER_MOUSE_BUTTON_NONE:
		return input.MouseButtonNone, 0
	default:
		return input.MouseButtonLeft, 1
	}
}

func (p *Page) mouse(ctx context.Context, kind input.DispatchMouseEventType, pt point, button input.MouseButton, buttons, clickCount, modifiers int64) error {
	return p.dispatchActionInput(ctx, input.CommandDispatchMouseEvent, &input.DispatchMouseEventParams{
		Type: kind, X: pt.x, Y: pt.y, Button: button, Buttons: buttons, ClickCount: clickCount, Modifiers: modifiers,
	})
}

// dispatchActionInput sends one input event of an action to the page, past
// the page's input guard (withAgentInput): while it is set, Chromium drops
// the event.
func (p *Page) dispatchActionInput(ctx context.Context, method string, params any) error {
	return p.withAgentInput(ctx, func() error { return p.call(ctx, method, params, nil) })
}

// pointer clicks or hovers an element or a point.
func (p *Page) pointer(ctx context.Context, a *leapmuxv1.BrowserPointerAction, click bool) error {
	e, at, err := p.resolve(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	target := point{}
	if at != nil {
		target = *at
	} else {
		if target, err = e.actionablePoint(ctx); err != nil {
			return err
		}
	}
	modifiers := int64(a.GetModifiers())
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseMoved, target, input.MouseButtonNone, 0, 0, modifiers); err != nil {
		return err
	}
	if !click {
		return nil
	}
	button, buttons := mouseButton(a.GetButton())
	count := int64(a.GetClickCount())
	if count <= 0 {
		count = 1
	}
	for i := int64(1); i <= count; i++ {
		if err := p.mouse(ctx, input.DispatchMouseEventTypeMousePressed, target, button, buttons, i, modifiers); err != nil {
			return err
		}
		if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseReleased, target, button, 0, i, modifiers); err != nil {
			return err
		}
	}
	return nil
}

// editableFn reports why an element takes no text, or "ok".
const editableFn = `function() {
	const e = this;
	if (e.nodeType !== 1) return 'not-element';
	if (e.isContentEditable) return 'ok';
	if (e.tagName === 'SELECT') return 'select';
	if (e.tagName !== 'INPUT' && e.tagName !== 'TEXTAREA') return 'not-editable';
	if (e.tagName === 'INPUT') {
		const t = (e.type || 'text').toLowerCase();
		if (['checkbox', 'radio', 'file', 'submit', 'button', 'reset', 'image', 'range', 'color', 'hidden'].includes(t)) return 'type:' + t;
	}
	if (e.disabled) return 'disabled';
	if (e.readOnly) return 'readonly';
	return 'ok';
}`

// selectContentFn selects the element's whole content, so inserted text
// replaces it.
const selectContentFn = `function() {
	if ((this.tagName === 'INPUT' || this.tagName === 'TEXTAREA') && typeof this.select === 'function') {
		this.select();
		return;
	}
	const range = this.ownerDocument.createRange();
	range.selectNodeContents(this);
	const selection = this.ownerDocument.getSelection();
	selection.removeAllRanges();
	selection.addRange(range);
}`

func editableRefusal(state string) error {
	switch {
	case state == "ok":
		return nil
	case state == "select":
		return &ActionError{Message: "the element is a <select>; use `leapmux browser select`"}
	case state == "disabled":
		return &ActionError{Message: "the element is disabled"}
	case state == "readonly":
		return &ActionError{Message: "the element is read-only"}
	case strings.HasPrefix(state, "type:"):
		return &ActionError{Message: fmt.Sprintf("the element is an <input type=%s>, which takes no text", strings.TrimPrefix(state, "type:"))}
	default:
		return &ActionError{Message: "the element takes no text: it is not an input, a textarea, or editable content"}
	}
}

// fill focuses an editable element, selects its content, and inserts the
// text; an empty text deletes the content. An agent's fill into a password
// field is refused (password.go).
func (p *Page) fill(ctx context.Context, actor Actor, approval writeApproval, a *leapmuxv1.BrowserFillAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	var state string
	if err := e.callOn(ctx, editableFn, &state); err != nil {
		return err
	}
	if err := editableRefusal(state); err != nil {
		return err
	}
	if err := e.focus(ctx); err != nil {
		return err
	}
	if err := p.checkKeyboardDestination(ctx, actor, approval); err != nil {
		return err
	}
	if err := e.callOn(ctx, selectContentFn, nil); err != nil {
		return err
	}
	if a.GetText() == "" {
		c, _ := parseChord("Delete", goruntime.GOOS)
		return p.sendKeys(ctx, actor, approval, c.keyEvents())
	}
	return p.insertText(ctx, actor, approval, a.GetText())
}

func (p *Page) insertText(ctx context.Context, actor Actor, approval writeApproval, text string) error {
	if err := p.checkKeyboardDestination(ctx, actor, approval); err != nil {
		return err
	}
	return p.call(ctx, input.CommandInsertText, &input.InsertTextParams{Text: text}, nil)
}

func (p *Page) sendKeys(ctx context.Context, actor Actor, approval writeApproval, events []*input.DispatchKeyEventParams) error {
	if err := p.checkKeyboardDestination(ctx, actor, approval); err != nil {
		return err
	}
	for _, event := range events {
		if err := p.dispatchActionInput(ctx, input.CommandDispatchKeyEvent, event); err != nil {
			return err
		}
	}
	return nil
}

// focusOptional focuses the element of an optional locator.
func (p *Page) focusOptional(ctx context.Context, loc *leapmuxv1.BrowserLocator) error {
	if loc.GetLocator() == nil {
		return nil
	}
	e, err := p.resolveElement(ctx, loc)
	if err != nil {
		return err
	}
	return e.focus(ctx)
}

// typeText types each character as key events, or inserts a character
// outside the US layout as text. An agent's text into a password field is
// refused (password.go).
func (p *Page) typeText(ctx context.Context, actor Actor, approval writeApproval, a *leapmuxv1.BrowserTypeAction) error {
	if err := p.focusOptional(ctx, a.GetLocator()); err != nil {
		return err
	}
	delay := time.Duration(a.GetDelayMs()) * time.Millisecond
	first := true
	for _, r := range a.GetText() {
		if !first && delay > 0 {
			if err := sleep(ctx, p.s.m.clock, delay, "browser", "type"); err != nil {
				return err
			}
		}
		first = false
		if events := typeEvents(r); events != nil {
			if err := p.sendKeys(ctx, actor, approval, events); err != nil {
				return err
			}
			continue
		}
		if err := p.insertText(ctx, actor, approval, string(r)); err != nil {
			return err
		}
	}
	return nil
}

// press presses one key or chord. An agent's key into a password field is
// refused (password.go).
func (p *Page) press(ctx context.Context, actor Actor, approval writeApproval, a *leapmuxv1.BrowserPressAction) error {
	c, err := parseChord(a.GetKeys(), goruntime.GOOS)
	if err != nil {
		return err
	}
	if err := p.focusOptional(ctx, a.GetLocator()); err != nil {
		return err
	}
	return p.sendKeys(ctx, actor, approval, c.keyEvents())
}

// selectFn sets the options of a <select> whose value or label matches,
// then dispatches input and change.
const selectFn = `function(values) {
	if (this.tagName !== 'SELECT') return {error: 'not-select'};
	if (this.disabled) return {error: 'disabled'};
	const options = Array.from(this.options);
	const matched = [];
	const missing = [];
	for (const v of values) {
		const o = options.find((o) => o.value === v || o.label === v || o.text.trim() === v);
		if (o) matched.push(o); else missing.push(v);
	}
	const list = options.map((o) => ({value: o.value, label: o.label}));
	if (missing.length) return {error: 'no-match', missing, options: list};
	if (!this.multiple && matched.length > 1) return {error: 'single'};
	for (const o of options) o.selected = matched.includes(o);
	this.dispatchEvent(new Event('input', {bubbles: true}));
	this.dispatchEvent(new Event('change', {bubbles: true}));
	return {selected: matched.map((o) => o.value)};
}`

type selectOutcome struct {
	Error   string   `json:"error"`
	Missing []string `json:"missing"`
	Options []struct {
		Value string `json:"value"`
		Label string `json:"label"`
	} `json:"options"`
}

// selectOptions sets the options of a <select>; a value that matches no
// option fails the action with the list of the options.
func (p *Page) selectOptions(ctx context.Context, a *leapmuxv1.BrowserSelectAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	if err := e.scrollIntoView(ctx); err != nil {
		return err
	}
	return e.selectValues(ctx, a.GetValues())
}

// selectValues sets the options of a <select> element, then dispatches input
// and change: the one path of the select action and of a popup's answer.
func (e *element) selectValues(ctx context.Context, values []string) error {
	var out selectOutcome
	if err := e.callOn(ctx, selectFn, &out, jsonArg(values)); err != nil {
		return err
	}
	switch out.Error {
	case "":
		return nil
	case "not-select":
		return &ActionError{Message: "the element is not a <select>; click it and pick an option instead"}
	case "disabled":
		return &ActionError{Message: "the <select> is disabled"}
	case "single":
		return &ActionError{Message: "the <select> takes one option, and the values match more than one"}
	default:
		var options []string
		for _, o := range out.Options {
			if o.Label == o.Value {
				options = append(options, fmt.Sprintf("%q", o.Value))
			} else {
				options = append(options, fmt.Sprintf("%q (value %q)", o.Label, o.Value))
			}
		}
		return &ActionError{Message: fmt.Sprintf("no option matches %s; the options are %s", quoteList(out.Missing), strings.Join(options, ", "))}
	}
}

func quoteList(values []string) string {
	quoted := make([]string, len(values))
	for i, v := range values {
		quoted[i] = fmt.Sprintf("%q", v)
	}
	return strings.Join(quoted, ", ")
}

// checkStateFn reads whether a checkable element is checked; null for one
// that is not checkable.
const checkStateFn = `function() {
	if (this.tagName === 'INPUT' && (this.type === 'checkbox' || this.type === 'radio')) return {checkable: true, checked: this.checked, radio: this.type === 'radio'};
	const role = this.getAttribute && this.getAttribute('role');
	if (['checkbox', 'switch', 'radio', 'menuitemcheckbox', 'menuitemradio'].includes(role)) return {checkable: true, checked: this.getAttribute('aria-checked') === 'true', radio: role === 'radio' || role === 'menuitemradio'};
	return {checkable: false};
}`

type checkState struct {
	Checkable bool `json:"checkable"`
	Checked   bool `json:"checked"`
	Radio     bool `json:"radio"`
}

// check clicks a checkbox, a radio, or a switch only when its state differs
// from the wanted one.
func (p *Page) check(ctx context.Context, a *leapmuxv1.BrowserCheckAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	var state checkState
	if err := e.callOn(ctx, checkStateFn, &state); err != nil {
		return err
	}
	if !state.Checkable {
		return &ActionError{Message: "the element is not a checkbox, a radio button, or a switch"}
	}
	if state.Checked == a.GetChecked() {
		return nil
	}
	if state.Radio && !a.GetChecked() {
		return &ActionError{Message: "a radio button cannot be unchecked; check another one of its group"}
	}
	at, err := e.actionablePoint(ctx)
	if err != nil {
		return err
	}
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseMoved, at, input.MouseButtonNone, 0, 0, 0); err != nil {
		return err
	}
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMousePressed, at, input.MouseButtonLeft, 1, 1, 0); err != nil {
		return err
	}
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseReleased, at, input.MouseButtonLeft, 0, 1, 0); err != nil {
		return err
	}
	if err := e.callOn(ctx, checkStateFn, &state); err != nil {
		return err
	}
	if state.Checked != a.GetChecked() {
		return &ActionError{Message: "the click did not change the state; the page may handle the click itself"}
	}
	return nil
}

// scroll turns the mouse wheel at an element's center, or at the viewport's
// center.
func (p *Page) scroll(ctx context.Context, a *leapmuxv1.BrowserScrollAction) error {
	at := p.viewportCenter()
	if a.GetLocator().GetLocator() != nil {
		e, pt, err := p.resolve(ctx, a.GetLocator())
		if err != nil {
			return err
		}
		if pt != nil {
			at = *pt
		} else {
			box, err := e.box(ctx)
			if err != nil {
				return err
			}
			if box == nil {
				return &ActionError{Message: "the element has no size"}
			}
			at = point{box.GetX() + box.GetWidth()/2, box.GetY() + box.GetHeight()/2}
		}
	}
	return p.dispatchActionInput(ctx, input.CommandDispatchMouseEvent, &wheelEventParams{
		Type: input.DispatchMouseEventTypeMouseWheel, X: at.x, Y: at.y, DeltaX: a.GetDeltaX(), DeltaY: a.GetDeltaY(),
	})
}

// wheelEventParams are Input.dispatchMouseEvent's parameters for a wheel
// event. cdproto's DispatchMouseEventParams omits a zero delta, and Chromium
// refuses a mouseWheel event without both deltaX and deltaY.
type wheelEventParams struct {
	Type      input.DispatchMouseEventType `json:"type"`
	X         float64                      `json:"x"`
	Y         float64                      `json:"y"`
	DeltaX    float64                      `json:"deltaX"`
	DeltaY    float64                      `json:"deltaY"`
	Modifiers int64                        `json:"modifiers,omitempty"`
}

func (p *Page) viewportCenter() point {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return point{float64(p.s.viewport.GetWidth()) / 2, float64(p.s.viewport.GetHeight()) / 2}
}

// drag presses at the source, moves in steps, and releases at the target.
// An HTML drag and drop runs through Chromium's drag interception: headless
// Chromium has no native drag loop, so the page's drag data comes back in
// Input.dragIntercepted, and the drag events go to the target from there.
func (p *Page) drag(ctx context.Context, a *leapmuxv1.BrowserDragAction) error {
	from, err := p.pointOf(ctx, a.GetFrom(), true)
	if err != nil {
		return err
	}
	to, err := p.pointOf(ctx, a.GetTo(), false)
	if err != nil {
		return err
	}
	events := p.proc.conn.Subscribe(p.sessionID)
	defer events.Close()
	if err := p.call(ctx, input.CommandSetInterceptDrags, &input.SetInterceptDragsParams{Enabled: true}, nil); err != nil {
		return err
	}
	defer func() {
		_ = p.call(context.WithoutCancel(ctx), input.CommandSetInterceptDrags, &input.SetInterceptDragsParams{Enabled: false}, nil)
	}()
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseMoved, from, input.MouseButtonNone, 0, 0, 0); err != nil {
		return err
	}
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMousePressed, from, input.MouseButtonLeft, 1, 1, 0); err != nil {
		return err
	}
	var data *input.DragData
	for step := 1; step <= dragSteps; step++ {
		at := point{from.x + (to.x-from.x)*float64(step)/dragSteps, from.y + (to.y-from.y)*float64(step)/dragSteps}
		if data == nil {
			if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseMoved, at, input.MouseButtonLeft, 1, 0, 0); err != nil {
				return err
			}
			// The interception event precedes the move's answer on the pipe,
			// so it is queued by now when the move started a drag.
			data = interceptedDrag(events)
			if data != nil {
				if err := p.dragEvent(ctx, input.DispatchDragEventTypeDragEnter, at, data); err != nil {
					return err
				}
			}
			continue
		}
		if err := p.dragEvent(ctx, input.DispatchDragEventTypeDragOver, at, data); err != nil {
			return err
		}
	}
	if data != nil {
		if err := p.dragEvent(ctx, input.DispatchDragEventTypeDrop, to, data); err != nil {
			return err
		}
	}
	return p.mouse(ctx, input.DispatchMouseEventTypeMouseReleased, to, input.MouseButtonLeft, 0, 1, 0)
}

func (p *Page) dragEvent(ctx context.Context, kind input.DispatchDragEventType, at point, data *input.DragData) error {
	return p.dispatchActionInput(ctx, input.CommandDispatchDragEvent, &input.DispatchDragEventParams{Type: kind, X: at.x, Y: at.y, Data: data})
}

// interceptedDrag reads a queued Input.dragIntercepted event without
// waiting.
func interceptedDrag(events *cdpconn.EventStream) *input.DragData {
	for {
		event, ok := events.TryNext()
		if !ok {
			return nil
		}
		if event.Method != "Input.dragIntercepted" {
			continue
		}
		var ev input.EventDragIntercepted
		if cdpconn.DecodeEvent(event, &ev) == nil && ev.Data != nil {
			return ev.Data
		}
	}
}

// pointOf is the point of a locator: an element's actionable center, or its
// box center when actionable is false, or the point itself.
func (p *Page) pointOf(ctx context.Context, loc *leapmuxv1.BrowserLocator, actionable bool) (point, error) {
	e, at, err := p.resolve(ctx, loc)
	if err != nil {
		return point{}, err
	}
	if at != nil {
		return *at, nil
	}
	if actionable {
		return e.actionablePoint(ctx)
	}
	if err := e.scrollIntoView(ctx); err != nil {
		return point{}, err
	}
	box, err := e.box(ctx)
	if err != nil {
		return point{}, err
	}
	if box == nil {
		return point{}, &ActionError{Message: "the drop target has no size"}
	}
	return point{box.GetX() + box.GetWidth()/2, box.GetY() + box.GetHeight()/2}, nil
}

// fileInputFn reports whether the element is a file input, and whether it
// takes several files.
const fileInputFn = `function() {
	return {file: this.tagName === 'INPUT' && this.type === 'file', multiple: !!this.multiple, disabled: !!this.disabled};
}`

// upload gives files to a file input.
func (p *Page) upload(ctx context.Context, a *leapmuxv1.BrowserUploadAction, beforeDispatch func()) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	var kind struct {
		File     bool `json:"file"`
		Multiple bool `json:"multiple"`
		Disabled bool `json:"disabled"`
	}
	if err := e.callOn(ctx, fileInputFn, &kind); err != nil {
		return err
	}
	switch {
	case !kind.File:
		return &ActionError{Message: "the element is not an <input type=file>"}
	case kind.Disabled:
		return &ActionError{Message: "the file input is disabled"}
	case len(a.GetPaths()) > 1 && !kind.Multiple:
		return &ActionError{Message: "the file input takes one file"}
	}
	if beforeDispatch != nil {
		beforeDispatch()
	}
	return p.callOn(ctx, e.sessionID, cdpdom.CommandSetFileInputFiles, &cdpdom.SetFileInputFilesParams{Files: a.GetPaths(), ObjectID: e.objectID}, nil)
}

// answerDialog accepts or dismisses the page's open JavaScript dialog.
func (p *Page) answerDialog(ctx context.Context, a *leapmuxv1.BrowserDialogAnswer) error {
	if p.Dialog() == nil {
		return &ActionError{Message: "no JavaScript dialog is open on the page"}
	}
	// The answer goes past the dialog race of p.call: it is the one call
	// that a dialog does not block.
	return p.proc.conn.Call(ctx, p.sessionID, cdppage.CommandHandleJavaScriptDialog, &cdppage.HandleJavaScriptDialogParams{Accept: a.GetAccept(), PromptText: a.GetPromptText()}, nil)
}

// eval runs an expression in the page, or with `el` bound to an element, and
// returns its result as JSON, cut at 64 KiB.
func (p *Page) eval(ctx context.Context, a *leapmuxv1.BrowserEvalAction) (string, error) {
	expression := strings.TrimRight(strings.TrimSpace(a.GetExpression()), "; \t\n")
	var result *runtime.RemoteObject
	var exception *runtime.ExceptionDetails
	if a.GetElement().GetLocator() != nil {
		e, err := p.resolveElement(ctx, a.GetElement())
		if err != nil {
			return "", err
		}
		evalCtx, cancel := context.WithTimeout(ctx, evalTimeout)
		defer cancel()
		var out runtime.CallFunctionOnResult
		if err := p.callOn(evalCtx, e.sessionID, runtime.CommandCallFunctionOn, &runtime.CallFunctionOnParams{
			FunctionDeclaration: "async function() { const el = this; return (" + expression + "\n); }",
			ObjectID:            e.objectID,
			ReturnByValue:       ptr(true),
			AwaitPromise:        ptr(true),
			UserGesture:         ptr(true),
		}, &out); err != nil {
			return "", evalCallError(err, evalCtx)
		}
		result, exception = out.Result, out.ExceptionDetails
	} else {
		var out runtime.EvaluateResult
		if err := p.call(ctx, runtime.CommandEvaluate, &runtime.EvaluateParams{
			Expression:    expression,
			ReturnByValue: ptr(true),
			AwaitPromise:  ptr(true),
			UserGesture:   ptr(true),
			Timeout:       runtime.TimeDelta(evalTimeout.Milliseconds()),
		}, &out); err != nil {
			return "", err
		}
		result, exception = out.Result, out.ExceptionDetails
	}
	if exception != nil {
		return "", &ActionError{Message: "the expression threw: " + exceptionText(exception)}
	}
	return evalJSON(result), nil
}

func evalCallError(err error, ctx context.Context) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &ActionError{Message: fmt.Sprintf("the expression did not finish within %s", evalTimeout)}
	}
	return err
}

// evalJSON encodes the eval result. A large string keeps its prefix. A
// large object, array or number returns a JSON object with a text preview.
// Undefined reads as null. NaN, Infinity, -0 and BigInt read as their text.
func evalJSON(result *runtime.RemoteObject) string {
	if result == nil {
		return "null"
	}
	text := string(result.Value)
	if text == "" {
		if result.UnserializableValue == "" {
			return "null"
		}
		return evalJSONPreview(string(result.UnserializableValue), "", "")
	}
	if len(text) <= maxEvalJSON {
		return text
	}
	if text[0] == '"' {
		var value string
		if json.Unmarshal(result.Value, &value) == nil {
			return evalJSONPreview(value, "", "")
		}
	}
	return evalJSONPreview(text, `{"truncated":true,"preview":`, "}")
}

// evalJSONPreview keeps the longest prefix that fits after JSON escaping.
func evalJSONPreview(value, prefix, suffix string) string {
	limit := maxEvalJSON - len(prefix) - len(suffix)
	low, high := 0, min(len(value), limit)
	best := []byte(`""`)
	for low <= high {
		middle := low + (high-low)/2
		end := middle
		for end < len(value) && !utf8.RuneStart(value[end]) {
			end--
		}
		encoded, _ := json.Marshal(value[:end])
		if len(encoded) <= limit {
			best = encoded
			low = middle + 1
		} else {
			high = middle - 1
		}
	}
	return prefix + string(best) + suffix
}

// ---- Navigation -------------------------------------------------------------

// navigateAndWait loads a URL and waits until the main frame commits it and
// reaches stage, up to 30 s; an empty stage waits for the commit alone. A
// navigation that fails fails with Chromium's error.
func (p *Page) navigateAndWait(ctx context.Context, url, stage string) error {
	before := p.navigationCount()
	var result cdppage.NavigateResult
	if err := p.call(ctx, cdppage.CommandNavigate, &cdppage.NavigateParams{URL: url}, &result); err != nil {
		return err
	}
	if result.ErrorText != "" {
		return &ActionError{Message: fmt.Sprintf("%s did not load: %s", url, result.ErrorText)}
	}
	if result.LoaderID == "" {
		// A navigation within the document, such as to a fragment.
		return nil
	}
	return p.waitForLoad(ctx, before, stage, navigationTimeout)
}

// navigationCount is the number of main-frame commits so far.
func (p *Page) navigationCount() uint64 {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.navigations
}

// waitForLoad waits until the main frame committed a navigation after
// before and reached the lifecycle stage, or until timeout; an empty stage
// waits for the commit alone. A timeout is not an error: the action's
// effects say what happened.
func (p *Page) waitForLoad(ctx context.Context, before uint64, stage string, timeout time.Duration) error {
	changes, unsubscribe := p.s.Subscribe()
	defer unsubscribe()
	timer := p.s.m.clock.NewTimer(timeout, "browser", "load")
	defer timer.Stop()
	for {
		p.s.mu.Lock()
		done := p.navigations > before && (stage == "" || p.lifecycle[stage])
		stopped := p.stopped
		p.s.mu.Unlock()
		if done || stopped {
			return nil
		}
		select {
		case <-changes:
		case <-timer.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// history goes back, forward, reloads, or stops the page.
func (p *Page) history(ctx context.Context, step leapmuxv1.BrowserHistoryStep) error {
	before := p.navigationCount()
	switch step {
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP:
		return p.call(ctx, cdppage.CommandStopLoading, nil, nil)
	case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD:
		if err := p.call(ctx, cdppage.CommandReload, &cdppage.ReloadParams{}, nil); err != nil {
			return err
		}
	default:
		var history cdppage.GetNavigationHistoryResult
		if err := p.call(ctx, cdppage.CommandGetNavigationHistory, nil, &history); err != nil {
			return err
		}
		index := history.CurrentIndex - 1
		if step == leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD {
			index = history.CurrentIndex + 1
		}
		if index < 0 || index >= int64(len(history.Entries)) {
			if step == leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD {
				return &ActionError{Message: "the page has no later page to go forward to"}
			}
			return &ActionError{Message: "the page has no earlier page to go back to"}
		}
		if err := p.call(ctx, cdppage.CommandNavigateToHistoryEntry, &cdppage.NavigateToHistoryEntryParams{EntryID: history.Entries[index].ID}, nil); err != nil {
			return err
		}
	}
	return p.waitForLoad(ctx, before, "DOMContentLoaded", navigationTimeout)
}

// ---- Pages and the viewport -------------------------------------------------

// pageAction opens, selects, or closes a page of the session.
func (s *Session) pageAction(ctx context.Context, a *leapmuxv1.BrowserPageAction) error {
	switch a.GetOperation() {
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW:
		_, err := s.openPage(ctx, a.GetUrl(), true)
		return err
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT:
		return s.selectPage(a.GetPageId())
	case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE:
		return s.closePage(ctx, a.GetPageId())
	default:
		return &ArgumentError{Message: "the page operation is missing: new, select, or close"}
	}
}

// openPage opens a page of the session at url (about:blank when empty), and
// makes it the active page when activate is true. A session holds at most
// MaxPages pages.
func (s *Session) openPage(ctx context.Context, url string, activate bool) (*Page, error) {
	s.mu.Lock()
	proc, contextID := s.proc, s.contextID
	if s.closed || proc == nil {
		s.mu.Unlock()
		return nil, errSessionClosed
	}
	if len(s.pages)+len(s.pageOpenings) >= MaxPages {
		s.mu.Unlock()
		return nil, &LimitError{Message: fmt.Sprintf("a browser tab holds at most %d pages; close one first", MaxPages)}
	}
	opening := s.reservePageLocked(proc)
	s.mu.Unlock()
	defer s.releasePageSlot(opening)
	p, err := s.createPage(ctx, opening, contextID, url)
	if err != nil {
		s.discardFailedPage(ctx, opening, p)
		return nil, err
	}
	s.mu.Lock()
	err = context.Cause(ctx)
	if err == nil {
		err = s.publishPageLocked(opening, p)
	}
	if err != nil {
		s.mu.Unlock()
		s.discardFailedPage(ctx, opening, p)
		return nil, err
	}
	if activate || s.active == "" {
		s.setActivePageLocked(p.id)
	}
	// A new page ends what the reopen of a last page said, such as that the
	// tab has no page (reopenLastPage).
	s.clearReopenStatusLocked()
	s.mu.Unlock()
	s.syncInputGuard()
	s.changed()
	return p, nil
}

// selectPage makes a page the session's active page.
func (s *Session) selectPage(pageID string) error {
	s.mu.Lock()
	if s.selectablePageLocked(pageID) == nil {
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("the browser tab has no page %s", pageID)}
	}
	s.setActivePageLocked(pageID)
	s.mu.Unlock()
	s.changed()
	return nil
}

// closePage closes a page of the session. The last page stays: closing the
// tab closes it.
func (s *Session) closePage(ctx context.Context, pageID string) error {
	s.mu.Lock()
	p := s.pages[pageID]
	switch {
	case p == nil:
		s.mu.Unlock()
		return &NotFoundError{Message: fmt.Sprintf("the browser tab has no page %s", pageID)}
	case len(s.pages) == 1:
		s.mu.Unlock()
		return &LimitError{Message: "a browser tab keeps at least one page; close the tab instead"}
	}
	proc := s.proc
	releaseHold, publish := s.removePageLocked(p)
	s.mu.Unlock()
	p.stop()
	releaseHold()
	if proc != nil {
		_ = proc.conn.Call(ctx, "", target.CommandCloseTarget, &target.CloseTargetParams{TargetID: p.targetID}, nil)
	}
	publish()
	return nil
}

// setViewport applies a viewport to every page of the session.
func (s *Session) setViewport(ctx context.Context, v *leapmuxv1.BrowserViewport) error {
	viewport := cloneViewport(v)
	if viewport.GetDeviceScaleFactor() == 0 {
		viewport.DeviceScaleFactor = 1
	}
	s.mu.Lock()
	s.viewport = viewport
	pages := s.sortedPagesLocked()
	s.mu.Unlock()
	for _, p := range pages {
		if err := p.call(ctx, emulation.CommandSetDeviceMetricsOverride, deviceMetrics(viewport), nil); err != nil {
			return err
		}
	}
	s.restartScreencast()
	s.changed()
	return nil
}

// answerSelectPopup sets the values that the user picked in a <select>
// popup, through the same path as the select action, and closes the popup.
// No value dismisses it without a change.
func (s *Session) answerSelectPopup(ctx context.Context, a *leapmuxv1.BrowserSelectPopupAnswer) error {
	s.mu.Lock()
	pop := s.popup
	if pop == nil || pop.world == nil || pop.state.GetPopupId() != a.GetPopupId() {
		s.mu.Unlock()
		return &NotFoundError{Message: "the <select> popup is no longer open"}
	}
	s.popup = nil
	s.mu.Unlock()
	s.changed()
	quoted, _ := json.Marshal(a.GetPopupId())
	var result runtime.EvaluateResult
	if err := pop.page.callOn(ctx, pop.world.key.sessionID, runtime.CommandEvaluate, &runtime.EvaluateParams{
		Expression:      "globalThis.__leapmuxPopupElement(" + string(quoted) + ")",
		UniqueContextID: pop.world.uniqueID,
	}, &result); err != nil {
		return err
	}
	// The lookup above also drops the world's reference to the element, so a
	// dismissal still makes it.
	if len(a.GetValues()) == 0 {
		return nil
	}
	if result.Result == nil || result.Result.ObjectID == "" {
		return &ActionError{Message: "the <select> of the popup is gone from the page"}
	}
	e := &element{p: pop.page, sessionID: pop.world.key.sessionID, objectID: result.Result.ObjectID}
	return e.selectValues(ctx, a.GetValues())
}
