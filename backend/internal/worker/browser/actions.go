package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	goruntime "runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/input"
	cdppage "github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/runtime"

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
	// evalTimeout limits an eval's script. It stops a runaway script; it is
	// not a tight CI bound, so it takes the same 30 s as navigationTimeout.
	// A loaded runner can need longer than 10 s for a simple getBoundingClientRect.
	evalTimeout = 30 * time.Second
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
	User       bool
	AgentTabID string
}

// CallerKey is the actor's read-cursor key in the console and network rings.
func (a Actor) CallerKey() string {
	if a.User {
		return UserCaller
	}
	return "agent:" + a.AgentTabID
}

// Controller refusals.
const (
	msgUserControls    = "the user controls this browser tab; wait with `leapmux browser wait --agent-control`"
	msgTakeControl     = "take control first"
	msgUserTookControl = "the user took control"
)

// errUserTookControl is the cause that cancels an agent's action when the
// user takes control.
var errUserTookControl = errors.New(msgUserTookControl)

// RefusedError is an action or a call that the session refuses without
// running it because of the controller, an open dialog, or the URL check.
type RefusedError struct{ Message string }

func (e *RefusedError) Error() string { return e.Message }

// ForbiddenError is an action that only the user may run, which an agent
// asked for. Unlike a RefusedError, no state of the tab lets it run.
type ForbiddenError struct{ Message string }

func (e *ForbiddenError) Error() string { return e.Message }

// msgWindowUserOnly is the refusal of an agent's window action.
const msgWindowUserOnly = "only the user can show the browser window"

// ActionError is an action that ran and failed: an element that is covered
// or disabled, a navigation that failed, or a script that threw.
type ActionError struct{ Message string }

func (e *ActionError) Error() string { return e.Message }

// ---- Action descriptors & dispatch -----------------------------------------

type actionScope int

const (
	actionScopePage actionScope = iota
	actionScopeWindow
	actionScopeRecord
	actionScopeHandoff
)

// actionSpec consolidates per-action actor rules, lock/controller policy,
// guard exemptions, validation, activity metadata, and execution dispatch.
type actionSpec struct {
	scope              actionScope
	userOnly           bool
	controllerExempt   bool
	allowPreparingPage bool
	allowOpenDialog    bool
	verb               string
	validate           func(allowOfflineDocuments bool) error
	describeTarget     func(s *Session) (string, string)
	run                func(ctx context.Context, s *Session, p *Page, options ActionOptions) (string, error)
}

func specForAction(req *leapmuxv1.ActOnBrowserRequest) actionSpec {
	switch a := req.GetAction().(type) {
	case nil:
		return actionSpec{
			verb: "unknown",
			validate: func(bool) error {
				return &ArgumentError{Message: "the request has no action"}
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_NavigateUrl:
		return actionSpec{
			verb: "goto",
			validate: func(allowOffline bool) error {
				return argumentURL(a.NavigateUrl, allowOffline)
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.navigateAndWait(ctx, a.NavigateUrl, "DOMContentLoaded")
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_History:
		return actionSpec{
			verb: historyStepVerb(a.History),
			validate: func(bool) error {
				switch a.History {
				case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_BACK,
					leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_FORWARD,
					leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_RELOAD,
					leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_STOP:
					return nil
				case leapmuxv1.BrowserHistoryStep_BROWSER_HISTORY_STEP_UNSPECIFIED:
					return &ArgumentError{Message: "the history step is missing: back, forward, reload, or stop"}
				default:
					return &ArgumentError{Message: "the history step must be back, forward, reload, or stop"}
				}
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.history(ctx, a.History)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Click:
		verb := "click"
		if a.Click.GetClickCount() >= 2 {
			verb = "dblclick"
		}
		return actionSpec{
			verb: verb,
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Click.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.pointer(ctx, a.Click, true)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Hover:
		return actionSpec{
			verb: "hover",
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Hover.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.pointer(ctx, a.Hover, false)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Fill:
		return actionSpec{
			verb: "fill",
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Fill.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.fill(ctx, a.Fill)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Type:
		return actionSpec{
			verb: "type",
			validate: func(bool) error {
				if d := a.Type.GetDelayMs(); d < 0 || d > maxTypeDelay {
					return &ArgumentError{Message: fmt.Sprintf("delay_ms must be between 0 and %d", maxTypeDelay)}
				}
				return nil
			},
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Type.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.typeText(ctx, a.Type)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Press:
		return actionSpec{
			verb: "press",
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Press.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.press(ctx, a.Press)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Select:
		return actionSpec{
			verb: "select",
			validate: func(bool) error {
				if len(a.Select.GetValues()) == 0 {
					return &ArgumentError{Message: "select needs at least one value"}
				}
				return nil
			},
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Select.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.selectOptions(ctx, a.Select)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Check:
		verb := "uncheck"
		if a.Check.GetChecked() {
			verb = "check"
		}
		return actionSpec{
			verb: verb,
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Check.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.check(ctx, a.Check)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Scroll:
		return actionSpec{
			verb: "scroll",
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Scroll.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.scroll(ctx, a.Scroll)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Drag:
		return actionSpec{
			verb: "drag",
			describeTarget: func(s *Session) (string, string) {
				ref, from := s.describeLocator(a.Drag.GetFrom())
				_, to := s.describeLocator(a.Drag.GetTo())
				if from == "" && to == "" {
					return ref, ""
				}
				return ref, from + " → " + to
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.drag(ctx, a.Drag)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Upload:
		return actionSpec{
			verb: "upload",
			validate: func(bool) error {
				if len(a.Upload.GetPaths()) == 0 {
					return &ArgumentError{Message: "the upload has no file"}
				}
				return nil
			},
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Upload.GetLocator())
			},
			run: func(ctx context.Context, _ *Session, p *Page, options ActionOptions) (string, error) {
				return "", p.upload(ctx, a.Upload, options.BeforeUploadDispatch)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Dialog:
		verb := "dialog dismiss"
		if a.Dialog.GetAccept() {
			verb = "dialog accept"
		}
		return actionSpec{
			verb:               verb,
			allowPreparingPage: true,
			allowOpenDialog:    true,
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return "", p.answerDialog(ctx, a.Dialog)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Eval:
		return actionSpec{
			verb: "eval",
			validate: func(bool) error {
				if strings.TrimSpace(a.Eval.GetExpression()) == "" {
					return &ArgumentError{Message: "the expression to evaluate is empty"}
				}
				return nil
			},
			describeTarget: func(s *Session) (string, string) {
				return s.describeLocator(a.Eval.GetElement())
			},
			run: func(ctx context.Context, _ *Session, p *Page, _ ActionOptions) (string, error) {
				return p.eval(ctx, a.Eval)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Page:
		selecting := a.Page.GetOperation() == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT
		return actionSpec{
			verb:               "page " + pageOperationVerb(a.Page.GetOperation()),
			allowPreparingPage: selecting,
			allowOpenDialog:    selecting,
			validate: func(allowOffline bool) error {
				if a.Page.GetOperation() == leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW && a.Page.GetUrl() != "" {
					return argumentURL(a.Page.GetUrl(), allowOffline)
				}
				return nil
			},
			run: func(ctx context.Context, s *Session, _ *Page, _ ActionOptions) (string, error) {
				return "", s.pageAction(ctx, a.Page)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Viewport:
		return actionSpec{
			verb: "viewport",
			validate: func(bool) error {
				return validateViewport(a.Viewport)
			},
			run: func(ctx context.Context, s *Session, _ *Page, _ ActionOptions) (string, error) {
				return "", s.setViewport(ctx, a.Viewport)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_SelectPopup:
		return actionSpec{
			verb: "select popup",
			run: func(ctx context.Context, s *Session, _ *Page, _ ActionOptions) (string, error) {
				return "", s.answerSelectPopup(ctx, a.SelectPopup)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Handoff:
		return actionSpec{
			scope: actionScopeHandoff,
			verb:  "handoff",
			validate: func(bool) error {
				return validateHandoff(a.Handoff)
			},
		}
	case *leapmuxv1.ActOnBrowserRequest_Record:
		return actionSpec{
			scope:            actionScopeRecord,
			controllerExempt: true,
			verb:             "record " + recordOperationVerb(a.Record.GetOperation()),
		}
	case *leapmuxv1.ActOnBrowserRequest_Window:
		return actionSpec{
			scope:    actionScopeWindow,
			userOnly: true,
			verb:     "window " + windowOperationVerb(a.Window.GetOperation()),
			validate: func(bool) error {
				if a.Window.GetOperation() == leapmuxv1.BrowserWindowOperation_BROWSER_WINDOW_OPERATION_UNSPECIFIED {
					return &ArgumentError{Message: "the window operation is missing: show or hide"}
				}
				return nil
			},
		}
	default:
		return actionSpec{
			verb: "unknown",
			run: func(context.Context, *Session, *Page, ActionOptions) (string, error) {
				return "", &ArgumentError{Message: fmt.Sprintf("the action %T is not supported", a)}
			},
		}
	}
}

// CheckActionActor refuses an action that the actor may never run, whatever
// the tab and its controller: an agent's window action. Act checks it first,
// and the service checks it before it resolves the tab.
func CheckActionActor(actor Actor, req *leapmuxv1.ActOnBrowserRequest) error {
	if specForAction(req).userOnly && !actor.User {
		return &ForbiddenError{Message: msgWindowUserOnly}
	}
	return nil
}

// checkControllerLocked checks whose turn it is. An exempt action can run under either controller.
func (s *Session) checkControllerLocked(actor Actor, exempt bool) error {
	if actor.User {
		if !exempt && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
			return &RefusedError{Message: msgTakeControl}
		}
		return nil
	}
	if !exempt && s.controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
		return &RefusedError{Message: msgUserControls}
	}
	return nil
}

// withActionLock runs fn under the session's action lock after verifying that
// actor holds control (unless exempt is true). For an agent caller, it arms
// agentCancel so taking control cancels fn and surfaces msgUserTookControl.
func (s *Session) withActionLock(ctx context.Context, actor Actor, exempt bool, fn func(context.Context) error) (err error) {
	if err := s.actionMu.Lock(ctx); err != nil {
		return context.Cause(ctx)
	}
	defer s.actionMu.Unlock()
	s.mu.Lock()
	if cause := context.Cause(ctx); cause != nil {
		s.mu.Unlock()
		return cause
	}
	if ctrlErr := s.checkControllerLocked(actor, exempt); ctrlErr != nil {
		s.mu.Unlock()
		return ctrlErr
	}
	actx := ctx
	if !actor.User && !exempt {
		var cancel context.CancelCauseFunc
		actx, cancel = context.WithCancelCause(ctx)
		s.agentCancel = cancel
		defer func() {
			s.mu.Lock()
			s.agentCancel = nil
			cause := context.Cause(actx)
			s.mu.Unlock()
			cancel(nil)
			if err != nil && errors.Is(cause, errUserTookControl) {
				err = &RefusedError{Message: msgUserTookControl}
			}
		}()
	}
	s.mu.Unlock()
	return fn(actx)
}

// Act runs one action under the session's action lock. Taking control
// cancels an agent action in flight. The activity log records its result.
//
// The window action is the user's alone, and it changes no page, so it runs
// under either controller and takes no action lock: showing the window never
// waits for an agent's action (window.go).
func (s *Session) Act(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest, options ActionOptions) (resp *leapmuxv1.ActOnBrowserResponse, err error) {
	activity := s.beginActivity(actor, req)
	defer func() { s.finishActivity(activity, err) }()
	spec := specForAction(req)
	if spec.userOnly && !actor.User {
		return nil, &ForbiddenError{Message: msgWindowUserOnly}
	}
	if spec.scope == actionScopeWindow {
		if err := spec.validateAction(s.key.Offline); err != nil {
			return nil, err
		}
		return s.windowAction(ctx, req.GetTarget().GetPageId(), req.GetWindow().GetOperation())
	}
	err = s.withActionLock(ctx, actor, spec.controllerExempt, func(actx context.Context) error {
		var actErr error
		resp, actErr = s.act(actx, actor, req, spec, activity, options)
		return actErr
	})
	if err != nil {
		return nil, err
	}
	return resp, nil
}

func (spec actionSpec) validateAction(allowOfflineDocuments bool) error {
	if spec.validate == nil {
		return nil
	}
	return spec.validate(allowOfflineDocuments)
}

func (s *Session) act(ctx context.Context, actor Actor, req *leapmuxv1.ActOnBrowserRequest, spec actionSpec, activity *leapmuxv1.BrowserActivityEntry, options ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
	if spec.scope == actionScopeRecord {
		// A recording acts on the session, not on a page: an open dialog or
		// an expected URL does not stop it.
		return s.record(ctx, actor, req.GetRecord())
	}
	if err := spec.validateAction(s.key.Offline); err != nil {
		return nil, err
	}
	if spec.scope == actionScopeHandoff {
		// A control change: it needs no page (handoff.go).
		return s.handOff(ctx, actor, req.GetHandoff())
	}
	if err := s.EnsureOpen(ctx); err != nil {
		return nil, err
	}
	if opened, ok, err := s.openFirstPage(ctx, req); ok {
		return opened, err
	}
	p, err := s.pageForAction(req, spec)
	if err != nil {
		return nil, err
	}
	if err := checkPageGuards(p, req, spec); err != nil {
		return nil, err
	}
	if activity != nil {
		if _, navigates := activityNavigationURL(req); !navigates {
			activity.Origin = urlOrigin(p.URL())
		}
	}
	mark := p.markEffects()
	evalJSON, err := spec.run(ctx, s, p, options)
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
func (s *Session) pageForAction(req *leapmuxv1.ActOnBrowserRequest, spec actionSpec) (*Page, error) {
	pageID := req.GetTarget().GetPageId()
	if pageAction := req.GetPage(); pageAction != nil {
		switch pageAction.GetOperation() {
		case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_SELECT, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_CLOSE:
			if pageAction.GetPageId() == "" {
				return nil, &ArgumentError{Message: "the page operation needs a page id"}
			}
			if pageID != "" && pageID != pageAction.GetPageId() {
				return nil, &ArgumentError{Message: "the request and the page operation specify different pages"}
			}
			pageID = pageAction.GetPageId()
		case leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_UNSPECIFIED, leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW:
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if answer := req.GetSelectPopup(); answer != nil && s.popup != nil && s.popup.state.GetPopupId() == answer.GetPopupId() {
		if pageID != "" && pageID != s.popup.page.id {
			return nil, &ArgumentError{Message: "the request targets a different page from the select popup"}
		}
		pageID = s.popup.page.id
	}
	p, err := s.resolvePageLocked(pageID)
	if err != nil || !p.preparing {
		return p, err
	}
	if spec.allowPreparingPage {
		return p, nil
	}
	return nil, errPagePreparing
}

// openFirstPage runs `page new` on an open session that has no ready page,
// which a last page that went away leaves when its reopen did not open another
// one (reopenLastPage). The action has no page to guard then, and the new page
// becomes the active one. ok is false for every other request, which act runs
// on its page.
func (s *Session) openFirstPage(ctx context.Context, req *leapmuxv1.ActOnBrowserRequest) (*leapmuxv1.ActOnBrowserResponse, bool, error) {
	a, isPage := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Page)
	if !isPage || a.Page.GetOperation() != leapmuxv1.BrowserPageOperation_BROWSER_PAGE_OPERATION_NEW ||
		req.GetTarget().GetPageId() != "" || req.GetExpectUrlPrefix() != "" {
		return nil, false, nil
	}
	s.mu.Lock()
	empty := s.readyPageCountLocked() == 0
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

// checkPageGuards checks the resolved page's URL and JavaScript dialog.
// Selecting a page with an open dialog lets the user see and answer it.
func checkPageGuards(p *Page, req *leapmuxv1.ActOnBrowserRequest, spec actionSpec) error {
	if !spec.allowOpenDialog {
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
// the title that the page has now. A nil page returns tab-only target info.
func (s *Session) targetInfo(p *Page) *leapmuxv1.BrowserTargetInfo {
	if p == nil {
		return &leapmuxv1.BrowserTargetInfo{TabId: s.tabID}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return &leapmuxv1.BrowserTargetInfo{TabId: s.tabID, PageId: p.id, Url: p.url, Title: stripNUL(p.title)}
}

// URL is the page's current URL.
func (p *Page) URL() string {
	p.s.mu.Lock()
	defer p.s.mu.Unlock()
	return p.url
}

// argumentURL applies the URL rule to a URL that a caller gave.
func argumentURL(url string, allowOfflineDocuments bool) error {
	if err := URLAllowedForMode(url, allowOfflineDocuments); err != nil {
		return &ArgumentError{Message: err.Error()}
	}
	return nil
}

func validateViewport(v *leapmuxv1.BrowserViewport) error {
	if v.GetWidth() < contracts.BrowserViewportMinSizePx || v.GetWidth() > contracts.BrowserViewportMaxSizePx || v.GetHeight() < contracts.BrowserViewportMinSizePx || v.GetHeight() > contracts.BrowserViewportMaxSizePx {
		return &ArgumentError{Message: fmt.Sprintf("the viewport must be between %d and %d CSS px on each side", contracts.BrowserViewportMinSizePx, contracts.BrowserViewportMaxSizePx)}
	}
	if scale := v.GetDeviceScaleFactor(); math.IsNaN(scale) || (scale != 0 && (scale < 1 || scale > contracts.BrowserViewportMaxDeviceScaleFactor)) {
		return &ArgumentError{Message: fmt.Sprintf("the device scale factor must be between 1 and %d", contracts.BrowserViewportMaxDeviceScaleFactor)}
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

// resolveActionable resolves a locator to either a bare viewport point or an
// actionable element, returning a release callback that the caller defers. The
// layout of the page stays locked until then (lockLayout).
func (p *Page) resolveActionable(ctx context.Context, loc *leapmuxv1.BrowserLocator) (*element, point, []iframePlacement, func(), error) {
	e, at, err := p.resolve(ctx, loc, false)
	if err != nil {
		return nil, point{}, nil, func() {}, err
	}
	if at != nil {
		unlock, err := p.lockLayout(ctx)
		if err != nil {
			return nil, point{}, nil, func() {}, err
		}
		return nil, *at, nil, unlock, nil
	}
	target, placements, unlock, err := e.actionablePoint(ctx)
	if err != nil {
		e.release(ctx)
		return nil, point{}, nil, func() {}, err
	}
	return e, target, placements, func() {
		unlock()
		e.release(ctx)
	}, nil
}

// pointer clicks or hovers an element or a point.
func (p *Page) pointer(ctx context.Context, a *leapmuxv1.BrowserPointerAction, click bool) error {
	e, target, placements, release, err := p.resolveActionable(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	defer release()
	modifiers := int64(a.GetModifiers())
	if err := p.movePointer(ctx, target, modifiers); err != nil {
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
		if e != nil {
			var verifyErr error
			if i == 1 {
				verifyErr = e.verifyPointerTargetWithPlacements(ctx, target, placements)
			} else {
				verifyErr = e.verifyPointerTarget(ctx, target)
			}
			if verifyErr != nil {
				return verifyErr
			}
		}
		if err := p.clickAt(ctx, target, button, buttons, i, modifiers); err != nil {
			return err
		}
	}
	return nil
}

func (p *Page) clickAt(ctx context.Context, at point, button input.MouseButton, buttons, count, modifiers int64) (err error) {
	return p.withAgentInput(ctx, func() (err error) {
		defer func() {
			if err != nil {
				p.releaseMouse(ctx, at, button, count, modifiers)
			}
		}()
		if err = p.mouse(ctx, input.DispatchMouseEventTypeMousePressed, at, button, buttons, count, modifiers); err != nil {
			return err
		}
		return p.mouse(ctx, input.DispatchMouseEventTypeMouseReleased, at, button, 0, count, modifiers)
	})
}

func (p *Page) releaseMouse(ctx context.Context, at point, button input.MouseButton, count, modifiers int64) {
	releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
	defer cancel()
	_ = p.mouse(releaseCtx, input.DispatchMouseEventTypeMouseReleased, at, button, 0, count, modifiers)
}

// fill focuses an editable element, selects its content, and inserts the
// text. Empty text deletes the content.
func (p *Page) fill(ctx context.Context, a *leapmuxv1.BrowserFillAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	defer e.release(ctx)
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
	if err := e.callOn(ctx, selectContentFn, nil); err != nil {
		return err
	}
	if a.GetText() == "" {
		c, _ := parseChord("Delete", goruntime.GOOS)
		return p.sendKeys(ctx, c.keyEvents())
	}
	return p.insertText(ctx, a.GetText())
}

func (p *Page) insertText(ctx context.Context, text string) error {
	return p.call(ctx, input.CommandInsertText, &input.InsertTextParams{Text: text}, nil)
}

func (p *Page) sendKeys(ctx context.Context, events []*input.DispatchKeyEventParams) error {
	if len(events) == 0 {
		return nil
	}
	return p.withAgentInput(ctx, func() error {
		var pressed []*input.DispatchKeyEventParams
		defer func() {
			if len(pressed) == 0 {
				return
			}
			releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
			defer cancel()
			modifiers := pressed[len(pressed)-1].Modifiers
			for _, p0 := range slices.Backward(pressed) {
				release := *p0
				modifiers &^= modifierBit(release.Key)
				release.Type = input.DispatchKeyEventTypeKeyUp
				release.Modifiers = modifiers
				release.Text, release.UnmodifiedText, release.Commands = "", "", nil
				_ = p.dispatchActionInput(releaseCtx, input.CommandDispatchKeyEvent, &release)
			}
		}()
		for _, event := range events {
			releasing := event.Type == input.DispatchKeyEventTypeKeyUp
			if !releasing {
				pressed = append(pressed, event)
			}
			if err := p.dispatchActionInput(ctx, input.CommandDispatchKeyEvent, event); err != nil {
				return err
			}
			if releasing {
				pressed = pressed[:len(pressed)-1]
			}
		}
		return nil
	})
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
	defer e.release(ctx)
	return e.focus(ctx)
}

// typeText types each character as key events, or inserts a character
// outside the US layout as text.
func (p *Page) typeText(ctx context.Context, a *leapmuxv1.BrowserTypeAction) error {
	if err := p.focusOptional(ctx, a.GetLocator()); err != nil {
		return err
	}
	delay := time.Duration(a.GetDelayMs()) * time.Millisecond
	text := strings.ReplaceAll(a.GetText(), "\r\n", "\n")
	if text == "" {
		return nil
	}
	hasKeyEvents := false
	for _, r := range text {
		if typeEvents(r) != nil {
			hasKeyEvents = true
			break
		}
	}
	dispatchAll := func() error {
		first := true
		for _, r := range text {
			if !first && delay > 0 {
				if err := sleep(ctx, p.s.m.clock, delay, "browser", "type"); err != nil {
					return err
				}
			}
			first = false
			if events := typeEvents(r); events != nil {
				if err := p.sendKeys(ctx, events); err != nil {
					return err
				}
				continue
			}
			if err := p.insertText(ctx, string(r)); err != nil {
				return err
			}
		}
		return nil
	}
	if delay == 0 && hasKeyEvents {
		return p.withAgentInput(ctx, dispatchAll)
	}
	return dispatchAll()
}

// press presses one key or chord.
func (p *Page) press(ctx context.Context, a *leapmuxv1.BrowserPressAction) error {
	c, err := parseChord(a.GetKeys(), goruntime.GOOS)
	if err != nil {
		return err
	}
	if err := p.focusOptional(ctx, a.GetLocator()); err != nil {
		return err
	}
	return p.sendKeys(ctx, c.keyEvents())
}

// selectOptions sets the options of a <select>; a value that matches no
// option fails the action with the list of the options.
func (p *Page) selectOptions(ctx context.Context, a *leapmuxv1.BrowserSelectAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	defer e.release(ctx)
	if err := e.scrollIntoView(ctx); err != nil {
		return err
	}
	return e.selectValues(ctx, a.GetValues())
}

// check clicks a checkbox, a radio, or a switch only when its state differs
// from the wanted one.
func (p *Page) check(ctx context.Context, a *leapmuxv1.BrowserCheckAction) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	defer e.release(ctx)
	var state checkState
	if err := e.callOn(ctx, checkStateFn, &state); err != nil {
		return err
	}
	if !state.Checkable {
		return &ActionError{Message: "the element is not a checkbox, a radio button, or a switch"}
	}
	if !state.Mixed && state.Checked == a.GetChecked() {
		return nil
	}
	if state.Radio && !a.GetChecked() {
		return &ActionError{Message: "a radio button cannot be unchecked; check another one of its group"}
	}
	at, placements, unlock, err := e.actionablePoint(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	if err := p.movePointer(ctx, at, 0); err != nil {
		return err
	}
	if err := e.verifyPointerTargetWithPlacements(ctx, at, placements); err != nil {
		return err
	}
	if err := e.callOn(ctx, checkStateFn, &state); err != nil {
		return err
	}
	if !state.Checkable {
		return &ActionError{Message: "the element is no longer checkable"}
	}
	if !state.Mixed && state.Checked == a.GetChecked() {
		return nil
	}
	if err := p.clickAt(ctx, at, input.MouseButtonLeft, 1, 1, 0); err != nil {
		return err
	}
	if err := e.callOn(ctx, checkStateFn, &state); err != nil {
		return err
	}
	if state.Mixed || state.Checked != a.GetChecked() {
		return &ActionError{Message: "the click did not change the state; the page may handle the click itself"}
	}
	return nil
}

// scroll turns the mouse wheel at an element's visible center, or at the
// viewport's center.
func (p *Page) scroll(ctx context.Context, a *leapmuxv1.BrowserScrollAction) error {
	unlock, err := p.lockLayout(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	at := p.viewportCenter()
	if a.GetLocator().GetLocator() != nil {
		e, pt, err := p.resolve(ctx, a.GetLocator(), false)
		if err != nil {
			return err
		}
		if pt != nil {
			at = *pt
		} else {
			defer e.release(ctx)
			if err := e.scrollIntoView(ctx); err != nil {
				return err
			}
			box, err := e.box(ctx)
			if err != nil {
				return err
			}
			if box == nil {
				return &ActionError{Message: "the element has no size"}
			}
			at = p.clampPointToViewport(box)
		}
	}
	if err := p.composeFrames(ctx, at); err != nil {
		return err
	}
	return p.dispatchActionInput(ctx, input.CommandDispatchMouseEvent, &wheelEventParams{
		Type: input.DispatchMouseEventTypeMouseWheel, X: at.x, Y: at.y, DeltaX: a.GetDeltaX(), DeltaY: a.GetDeltaY(),
	})
}

// clampPointToViewport returns the center of the element box's visible slice
// inside the viewport, or clamps its center into the viewport when disjoint.
func (p *Page) clampPointToViewport(box *leapmuxv1.BrowserRect) point {
	p.s.mu.Lock()
	w, h := float64(p.s.viewport.GetWidth()), float64(p.s.viewport.GetHeight())
	p.s.mu.Unlock()
	center := point{box.GetX() + box.GetWidth()/2, box.GetY() + box.GetHeight()/2}
	if w <= 0 || h <= 0 {
		return center
	}
	left := max(0.0, box.GetX())
	top := max(0.0, box.GetY())
	right := min(w, box.GetX()+box.GetWidth())
	bottom := min(h, box.GetY()+box.GetHeight())
	if right > left && bottom > top {
		return point{(left + right) / 2, (top + bottom) / 2}
	}
	return point{
		min(max(0.0, center.x), max(0.0, w-1)),
		min(max(0.0, center.y), max(0.0, h-1)),
	}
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
	to, err := p.dropPoint(ctx, a.GetTo())
	if err != nil {
		return err
	}
	source, from, placements, releaseSource, err := p.resolveActionable(ctx, a.GetFrom())
	if err != nil {
		return err
	}
	defer releaseSource()
	events := p.proc.conn.Subscribe(p.sessionID)
	defer events.Close()
	if err := p.call(ctx, input.CommandSetInterceptDrags, &input.SetInterceptDragsParams{Enabled: true}, nil); err != nil {
		return err
	}
	var data *input.DragData
	at := from
	pressed := false
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
		defer cancel()
		if pressed {
			if data != nil {
				_ = p.dragEvent(cleanupCtx, input.DispatchDragEventTypeDragCancel, at, data)
			}
			_ = p.mouse(cleanupCtx, input.DispatchMouseEventTypeMouseReleased, at, input.MouseButtonLeft, 0, 1, 0)
		}
		_ = p.call(cleanupCtx, input.CommandSetInterceptDrags, &input.SetInterceptDragsParams{Enabled: false}, nil)
	}()
	if err := p.movePointer(ctx, from, 0); err != nil {
		return err
	}
	if source != nil {
		if err := source.verifyPointerTargetWithPlacements(ctx, from, placements); err != nil {
			return err
		}
	}
	pressed = true
	if err := p.mouse(ctx, input.DispatchMouseEventTypeMousePressed, from, input.MouseButtonLeft, 1, 1, 0); err != nil {
		return err
	}
	if _, byPoint := a.GetTo().GetLocator().(*leapmuxv1.BrowserLocator_Point); !byPoint {
		if to, err = p.dropPoint(ctx, a.GetTo()); err != nil {
			return err
		}
	}
	if err := p.composeFrames(ctx, to); err != nil {
		return err
	}
	return p.withAgentInput(ctx, func() error {
		dragOverSent := false
		for step := 1; step <= dragSteps; step++ {
			at = point{from.x + (to.x-from.x)*float64(step)/dragSteps, from.y + (to.y-from.y)*float64(step)/dragSteps}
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
			dragOverSent = true
		}
		if data != nil {
			if !dragOverSent {
				if err := p.dragEvent(ctx, input.DispatchDragEventTypeDragOver, to, data); err != nil {
					return err
				}
			}
			if err := p.dragEvent(ctx, input.DispatchDragEventTypeDrop, to, data); err != nil {
				return err
			}
			data = nil
		}
		if err := p.mouse(ctx, input.DispatchMouseEventTypeMouseReleased, to, input.MouseButtonLeft, 0, 1, 0); err != nil {
			return err
		}
		pressed = false
		return nil
	})
}

func (p *Page) dragEvent(ctx context.Context, kind input.DispatchDragEventType, at point, data *input.DragData) error {
	return p.dispatchActionInput(ctx, input.CommandDispatchDragEvent, &input.DispatchDragEventParams{Type: kind, X: at.x, Y: at.y, Data: data})
}

// interceptedDrag reads a queued Input.dragIntercepted event without waiting.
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

// dropPoint gives the center of a drop target after scrolling it into view.
func (p *Page) dropPoint(ctx context.Context, loc *leapmuxv1.BrowserLocator) (point, error) {
	e, at, err := p.resolve(ctx, loc, false)
	if err != nil {
		return point{}, err
	}
	if at != nil {
		return *at, nil
	}
	defer e.release(ctx)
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

// upload gives files to a file input.
func (p *Page) upload(ctx context.Context, a *leapmuxv1.BrowserUploadAction, beforeDispatch func()) error {
	e, err := p.resolveElement(ctx, a.GetLocator())
	if err != nil {
		return err
	}
	defer e.release(ctx)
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
	return e.setFileInputFiles(ctx, a.GetPaths())
}

// answerDialog accepts or dismisses the page's open JavaScript dialog.
func (p *Page) answerDialog(ctx context.Context, a *leapmuxv1.BrowserDialogAnswer) error {
	if p.Dialog() == nil {
		return &ActionError{Message: "no JavaScript dialog is open on the page"}
	}
	// The answer goes past the dialog race of p.call: it is the one call
	// that a dialog does not block.
	return p.callDirect(ctx, cdppage.CommandHandleJavaScriptDialog, &cdppage.HandleJavaScriptDialogParams{Accept: a.GetAccept(), PromptText: a.GetPromptText()}, nil)
}

// eval runs an expression in the page, or with `el` bound to an element, and
// returns its result as JSON, cut at 64 KiB. For element-scoped scripts, it
// tries an expression wrap first and retries once as a function body on a
// JavaScript SyntaxError so multi-statement scripts with explicit `return`
// work alongside bare expressions.
func (p *Page) eval(ctx context.Context, a *leapmuxv1.BrowserEvalAction) (string, error) {
	evalCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := p.s.m.clock.AfterFunc(evalTimeout, func() { cancel(errEvalTimeout) }, "browser", "eval")
	defer timer.Stop()
	expression := strings.TrimRight(strings.TrimSpace(a.GetExpression()), "; \t\r\n")
	var result *runtime.RemoteObject
	var exception *runtime.ExceptionDetails
	if a.GetElement().GetLocator() != nil {
		e, err := p.resolveElementInWorld(evalCtx, a.GetElement(), true)
		if err != nil {
			return "", evalCallError(err, evalCtx)
		}
		defer e.release(ctx)
		callElementEval := func(decl string) (runtime.CallFunctionOnResult, error) {
			var out runtime.CallFunctionOnResult
			err := p.callOn(evalCtx, e.sessionID, runtime.CommandCallFunctionOn, &runtime.CallFunctionOnParams{
				FunctionDeclaration: decl,
				ObjectID:            e.objectID,
				ReturnByValue:       new(true),
				AwaitPromise:        new(true),
				UserGesture:         new(true),
			}, &out)
			if err != nil && errors.Is(context.Cause(evalCtx), errEvalTimeout) {
				termCtx, termCancel := context.WithTimeout(context.WithoutCancel(ctx), pageCallTimeout)
				_ = p.proc.conn.Call(termCtx, e.sessionID, runtime.CommandTerminateExecution, nil, nil)
				termCancel()
			}
			return out, err
		}
		out, err := callElementEval("async function() { const el = this; return (" + expression + "\n); }")
		if evalCtx.Err() == nil && isJSSyntaxError(err, out.ExceptionDetails) {
			out, err = callElementEval("async function() { const el = this; " + expression + "\n}")
		}
		if err != nil {
			return "", evalCallError(err, evalCtx)
		}
		result, exception = out.Result, out.ExceptionDetails
	} else {
		var out runtime.EvaluateResult
		if err := p.call(evalCtx, runtime.CommandEvaluate, &runtime.EvaluateParams{
			Expression:    expression,
			ReturnByValue: new(true),
			AwaitPromise:  new(true),
			UserGesture:   new(true),
			Timeout:       runtime.TimeDelta(evalTimeout.Milliseconds()),
		}, &out); err != nil {
			return "", evalCallError(err, evalCtx)
		}
		result, exception = out.Result, out.ExceptionDetails
	}
	if exception != nil {
		return "", &ActionError{Message: "the expression threw: " + exceptionText(exception)}
	}
	return evalJSON(result), nil
}

func isJSSyntaxError(err error, exception *runtime.ExceptionDetails) bool {
	if exception != nil {
		if exception.Exception != nil && exception.Exception.ClassName == "SyntaxError" {
			return true
		}
		return strings.Contains(exceptionText(exception), "SyntaxError")
	}
	if cdpErr, ok := errors.AsType[*cdpconn.Error](err); ok {
		return strings.Contains(cdpErr.Message, "SyntaxError") || strings.Contains(cdpErr.Data, "SyntaxError")
	}
	return false
}

var errEvalTimeout = errors.New("browser evaluation timed out")

func evalCallError(err error, ctx context.Context) error {
	if errors.Is(context.Cause(ctx), errEvalTimeout) || cdpErrorIs(err, "Execution was terminated") {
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
		for end > 0 && end < len(value) && !utf8.RuneStart(value[end]) {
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
