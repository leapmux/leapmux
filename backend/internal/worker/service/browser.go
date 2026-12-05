package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	"github.com/leapmux/leapmux/channelwire"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	// maxAgentUploadBytes caps one file that an agent uploads to a page.
	maxAgentUploadBytes = 64 << 20

	msgBrowsersDisabled  = "browsers are disabled on this Worker"
	msgNoDefaultBrowser  = "this tab owns no browser tab and is bound to none; run `leapmux browser open <url>`"
	msgBrowserTabNeeded  = "tab_id is required"
	msgRelayedUpload     = "upload from the Worker that hosts the browser tab"
	msgStreamUnavailable = "stream binding unavailable"
)

// registerBrowserHandlers registers WorkerBrowserService. Every method is
// owner-only; the methods that only a user may call declare
// SCOPE_BROWSER_CONTROL in browser.proto, so the registrar refuses an agent
// before the handler runs.
func registerBrowserHandlers(o ownerOnlyRegistrar, svc *Service) {
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, dispatchTracked, svc.handleWatchBrowser)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure, dispatchPlain, svc.handleSendBrowserInput)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, dispatchPlain, svc.handleSetBrowserControl)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, dispatchPlain, svc.handleBindBrowserTab)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, dispatchTracked, svc.handleInspectBrowser)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, dispatchTracked, svc.handleActOnBrowser)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceWaitForBrowserProcedure, dispatchTracked, svc.handleWaitForBrowser)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure, dispatchTracked, svc.handleListBrowserTabs)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceSetBrowserPickerProcedure, dispatchTracked, svc.handleSetBrowserPicker)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceListBrowserDevServersProcedure, dispatchPlain, svc.handleListBrowserDevServers)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceAnswerBrowserApprovalProcedure, dispatchPlain, svc.handleAnswerBrowserApproval)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, dispatchTracked, svc.handleOpenBrowserCdpEndpoint)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure, dispatchPlain, svc.handleSetBrowserRawCdp)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure, dispatchPlain, svc.handleListBrowserProfiles)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure, dispatchPlain, svc.handleDeleteBrowserProfile)
	registerBrowserEvidenceHandlers(o, svc)
}

// browserActor separates account-level tab access from browser control.
func browserActor(caller channel.Caller) browser.Actor {
	if callerIsBrowserUser(caller) {
		return browser.Actor{User: true}
	}
	return browser.Actor{ScopedAccount: caller.IsDirectAccount(), AgentTabID: caller.SourceTabID}
}

// browserCall is a call that resolved its tab.
type browserCall struct {
	ctx     context.Context
	release func()
	owner   userid.UserID
	actor   browser.Actor
	tabID   string
	session browserSession
	stored  browserRow
}

// browserRow is a BROWSER tab's stored row, decoded.
type browserRow struct {
	row     db.WorkerTabPayload
	payload *leapmuxv1.BrowserTabPayload
}

// agentMayUse reports whether an agent's tab owns the row or is bound to it.
// An empty tab id matches no row, and an empty owner or binding matches no
// agent.
func (r browserRow) agentMayUse(agentTabID string) bool {
	return agentTabID != "" && (agentTabID == r.payload.GetOwnerTabId() || agentTabID == r.payload.GetBoundAgentId())
}

// readBrowserRow reads a BROWSER tab's row; ok is false when no such row
// exists.
func (svc *Service) readBrowserRow(ctx context.Context, caller channel.Caller, tabID string) (browserRow, bool, error) {
	owner, ownerOK := userid.OwnerFilter(caller.UserID)
	if !ownerOK || !tabcreation.ValidTabID(tabID) {
		return browserRow{}, false, nil
	}
	row, err := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return browserRow{}, false, nil
	}
	if err != nil {
		return browserRow{}, false, err
	}
	if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_BROWSER {
		return browserRow{}, false, nil
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return browserRow{}, false, err
	}
	return browserRow{row: row, payload: payload.GetBrowser()}, true, nil
}

// defaultBrowserTab is an agent's default tab: the newest BROWSER row, by
// created_at and then rowid, that the agent owns or is bound to.
func (svc *Service) defaultBrowserTab(ctx context.Context, caller channel.Caller) (string, bool, error) {
	owner, ownerOK := userid.OwnerFilter(caller.UserID)
	if !ownerOK || caller.SourceTabID == "" {
		return "", false, nil
	}
	rows, err := svc.Queries.ListWorkerTabPayloadsByUserAndType(ctx, db.ListWorkerTabPayloadsByUserAndTypeParams{
		UserID:  owner,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
	})
	if err != nil {
		return "", false, err
	}
	for _, row := range rows {
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			slog.Warn("browser: skip an unreadable tab row", "tab_id", row.TabID, "error", err)
			continue
		}
		if (browserRow{row: row, payload: payload.GetBrowser()}).agentMayUse(caller.SourceTabID) {
			return row.TabID, true, nil
		}
	}
	return "", false, nil
}

// browserCallRequest is what a browser method states for resolveBrowserCall.
type browserCallRequest struct {
	// tabID is the addressed tab; empty selects an agent's default tab.
	tabID string
	// scope is the scope that the method requires.
	scope leapmuxv1.Scope
	// summary is the call's CLI command, such as "snapshot", which an OPEN
	// approval shows the user as the waiting call.
	summary string
	// approvalTimeoutMs is how long an agent's call waits for the user's OPEN
	// approval; 0 selects the default.
	approvalTimeoutMs int32
	// action lets a refused OPEN approval record the authenticated agent's
	// action. An unguarded navigation may also report a missing default.
	action *leapmuxv1.ActOnBrowserRequest
}

// resolveBrowserCall resolves the call's tab (resolveBrowserTab), and then
// applies the agent policy ASK: an agent's first call in the session waits
// for the user's OPEN approval, up to call.approvalTimeoutMs. The wait runs
// after the tab's lock is released, so the tab's close never waits behind
// it. On a refusal it answers and reports false.
func (svc *Service) resolveBrowserCall(ctx context.Context, caller channel.Caller, call browserCallRequest, sender channel.ResponseWriter) (*browserCall, bool) {
	resolved, ok := svc.resolveBrowserTab(ctx, caller, call.tabID, call.scope, sender)
	if !ok {
		return nil, false
	}
	if resolved == nil {
		action := call.action
		if action.GetReportMissingDefault() && action.GetTarget().GetPageId() == "" && action.GetExpectUrlPrefix() == "" {
			if _, navigating := action.GetAction().(*leapmuxv1.ActOnBrowserRequest_NavigateUrl); navigating {
				sendProtoResponse(sender, &leapmuxv1.ActOnBrowserResponse{MissingDefault: true})
				return nil, false
			}
		}
		sendNotFoundError(sender, msgNoDefaultBrowser)
		return nil, false
	}
	if !resolved.actor.UsesAccountTabs() && svc.browserPolicy.Get() == leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK {
		if err := resolved.session.AdmitAgent(resolved.ctx, resolved.actor, call.summary, call.approvalTimeoutMs, call.scope != leapmuxv1.Scope_SCOPE_BROWSER_READ && call.action.GetRecord() == nil); err != nil {
			if call.action != nil {
				resolved.session.LogRefusal(resolved.actor, call.action, err)
			}
			resolved.sendError(sender, err)
			resolved.release()
			return nil, false
		}
	}
	if cause := context.Cause(resolved.ctx); cause != nil {
		if !resolved.actor.User && call.action != nil {
			resolved.session.LogRefusal(resolved.actor, call.action, cause)
		}
		sendBrowserCallError(sender, cause)
		resolved.release()
		return nil, false
	}
	return resolved, true
}

// resolveBrowserTab applies the shared rules of a browser method, in the
// plan's order: the archive, then the availability and the agent policy OFF,
// then the tab and its ownership. It registers the tab's session under the
// tab's lock. A nil result with true means there is no implicit default.
// On a refusal it answers and reports false.
func (svc *Service) resolveBrowserTab(ctx context.Context, caller channel.Caller, tabID string, scope leapmuxv1.Scope, sender channel.ResponseWriter) (*browserCall, bool) {
	actor := browserActor(caller)
	if tabID == "" {
		if actor.UsesAccountTabs() {
			if svc.refuseBrowsersDisabled(sender) {
				return nil, false
			}
			sendInvalidArgument(sender, msgBrowserTabNeeded)
			return nil, false
		}
		id, found, err := svc.defaultBrowserTab(ctx, caller)
		if err != nil {
			sendInternalError(sender, err.Error())
			return nil, false
		}
		if !found {
			if svc.refuseBrowsersDisabled(sender) || svc.refuseAgentBrowsersOff(actor, sender) {
				return nil, false
			}
			return nil, true
		}
		tabID = id
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	row, found, err := svc.readBrowserRow(ctx, caller, tabID)
	if err != nil {
		sendInternalError(sender, err.Error())
		return nil, false
	}
	if found && refuseArchivedWrite(sender, scope, row.row.WorkspaceArchived, "browser tab") {
		return nil, false
	}
	if svc.refuseBrowsersDisabled(sender) || svc.refuseAgentBrowsersOff(actor, sender) {
		return nil, false
	}
	if !found {
		sendNotFoundError(sender, fmt.Sprintf("no browser tab %s; run `leapmux browser open <url>`", tabID))
		return nil, false
	}
	if !actor.UsesAccountTabs() && !row.agentMayUse(actor.AgentTabID) {
		sendFailedPrecondition(sender, errForeignBrowserTab+"; ask the user to bind it to you")
		return nil, false
	}
	if err := svc.checkBrowserClosing(ctx, caller.UserID, tabID); err != nil {
		sendBrowserCallError(sender, err)
		return nil, false
	}
	session, err := svc.Browsers.Session(ctx, browser.SessionKey{
		UserID:          caller.UserID,
		TabID:           tabID,
		URL:             row.payload.GetUrl(),
		OwnerTabID:      row.payload.GetOwnerTabId(),
		BoundAgentID:    row.payload.GetBoundAgentId(),
		NetworkWorkerID: row.payload.GetNetworkWorkerId(),
		Profile:         row.payload.GetProfile(),
		WorkingDir:      row.row.WorkingDir,
		Restored:        row.row.CreatedAt.Before(svc.startedAt),
	})
	if err != nil {
		sendBrowserSessionError(sender, err)
		return nil, false
	}
	if !browserSessionOwnedBy(session, caller.UserID) {
		sendNotFoundError(sender, "browser tab not found")
		return nil, false
	}
	if _, known := svc.browserTabs.knownPage(tabID); !known {
		svc.browserTabs.rememberPage(tabID, browser.TabPageMetadata{
			URL:   row.payload.GetUrl(),
			Title: row.payload.GetTitle(),
		})
	}
	callCtx, release := svc.browserTabs.beginUse(ctx, caller.UserID, actor, tabID, scope)
	return &browserCall{ctx: callCtx, release: release, owner: caller.UserID, actor: actor, tabID: tabID, session: session, stored: row}, true
}

// refuseBrowsersDisabled answers when the Worker runs no browsers, and
// reports whether it answered.
func (svc *Service) refuseBrowsersDisabled(sender channel.ResponseWriter) bool {
	if svc.BrowserEnabled && svc.Browsers != nil {
		return false
	}
	sendFailedPrecondition(sender, msgBrowsersDisabled)
	return true
}

// browserErrorCode maps an error of a session to its status code: an
// invalid argument is InvalidArgument; a stale or unknown ref, or another
// missing object, is NotFound; an action that only the user may run is
// PermissionDenied; a refusal by the controller, the ownership, an open
// dialog, or a limit is FailedPrecondition; a Worker that cannot run a
// browser, or a network Worker that the tab's route cannot reach, is
// Unavailable; and an action that ran and failed is Aborted.
func browserErrorCode(err error) codes.Code {
	var (
		argument    *browser.ArgumentError
		notFound    *browser.NotFoundError
		forbidden   *browser.ForbiddenError
		refused     *browser.RefusedError
		limit       *browser.LimitError
		unavailable *browser.UnavailableError
		route       *browser.RouteError
		action      *browser.ActionError
	)
	switch {
	case errors.As(err, &argument), errors.Is(err, browser.ErrURLNotAllowed):
		return codes.InvalidArgument
	case errors.As(err, &forbidden):
		return codes.PermissionDenied
	case errors.As(err, &notFound), errors.Is(err, browser.ErrStaleRef), errors.Is(err, browser.ErrUnknownRef):
		return codes.NotFound
	case errors.As(err, &refused), errors.As(err, &limit):
		return codes.FailedPrecondition
	case errors.As(err, &unavailable), errors.As(err, &route):
		return codes.Unavailable
	case errors.As(err, &action):
		return codes.Aborted
	case errors.Is(err, context.Canceled):
		return codes.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return codes.DeadlineExceeded
	default:
		return codes.Internal
	}
}

// sendBrowserSessionError answers an error of a session with its code.
func sendBrowserSessionError(sender channel.ResponseWriter, err error) {
	_ = sender.SendError(int32(browserErrorCode(err)), err.Error())
}

// targetInfo is the tab and the page that a call acted on, as they are now.
func targetInfo(session browserSession, pageID string) *leapmuxv1.BrowserTargetInfo {
	state := session.State()
	if pageID == "" {
		pageID = state.GetActivePageId()
	}
	info := &leapmuxv1.BrowserTargetInfo{TabId: session.TabID(), PageId: pageID}
	for _, page := range state.GetPages() {
		if page.GetPageId() == pageID {
			info.Url, info.Title = page.GetUrl(), page.GetTitle()
		}
	}
	return info
}

// ---- InspectBrowser, ActOnBrowser, WaitForBrowser ---------------------------

func (svc *Service) handleInspectBrowser(ctx context.Context, caller channel.Caller, req *leapmuxv1.InspectBrowserRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ, summary: browser.InspectVerb(req), approvalTimeoutMs: req.GetApprovalTimeoutMs()}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	pageID := req.GetTarget().GetPageId()
	resp := &leapmuxv1.InspectBrowserResponse{}
	var err error
	var target *leapmuxv1.BrowserTargetInfo
	switch q := req.GetQuery().(type) {
	case *leapmuxv1.InspectBrowserRequest_Snapshot:
		var r *leapmuxv1.BrowserSnapshotResult
		if r, target, err = inspectAfterOpen(ctx, call.session, func() (*leapmuxv1.BrowserSnapshotResult, *leapmuxv1.BrowserTargetInfo, error) {
			return call.session.Snapshot(ctx, pageID, q.Snapshot)
		}); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Snapshot{Snapshot: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Find:
		var r *leapmuxv1.BrowserFindResult
		if r, target, err = inspectAfterOpen(ctx, call.session, func() (*leapmuxv1.BrowserFindResult, *leapmuxv1.BrowserTargetInfo, error) {
			return call.session.Find(ctx, pageID, q.Find)
		}); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Find{Find: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Screenshot:
		var r *leapmuxv1.BrowserScreenshotResult
		if r, target, err = call.session.Screenshot(ctx, pageID, q.Screenshot); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Screenshot{Screenshot: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Console:
		var r *leapmuxv1.BrowserConsoleResult
		if r, target, err = inspectAfterOpen(ctx, call.session, func() (*leapmuxv1.BrowserConsoleResult, *leapmuxv1.BrowserTargetInfo, error) {
			return call.session.Console(pageID, call.actor.CallerKey(), q.Console)
		}); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Console{Console: r}
		}
	case *leapmuxv1.InspectBrowserRequest_NetworkList:
		var r *leapmuxv1.BrowserNetworkListResult
		if r, target, err = inspectAfterOpen(ctx, call.session, func() (*leapmuxv1.BrowserNetworkListResult, *leapmuxv1.BrowserTargetInfo, error) {
			return call.session.NetworkList(pageID, call.actor.CallerKey(), q.NetworkList)
		}); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_NetworkList{NetworkList: r}
		}
	case *leapmuxv1.InspectBrowserRequest_NetworkGet:
		var r *leapmuxv1.BrowserNetworkGetResult
		if r, target, err = inspectAfterOpen(ctx, call.session, func() (*leapmuxv1.BrowserNetworkGetResult, *leapmuxv1.BrowserTargetInfo, error) {
			return call.session.NetworkGet(ctx, pageID, call.actor.CallerKey(), q.NetworkGet)
		}); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_NetworkGet{NetworkGet: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Read:
		var r *leapmuxv1.BrowserReadResult
		if r, target, err = call.session.Read(ctx, call.actor, pageID, q.Read); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Read{Read: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Picks:
		var r *leapmuxv1.BrowserPicksResult
		if r, err = call.session.Picks(call.actor.CallerKey(), q.Picks); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Picks{Picks: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Activity:
		var r *leapmuxv1.BrowserActivityResult
		if r, err = call.session.Activity(q.Activity); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Activity{Activity: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Recordings:
		var r *leapmuxv1.BrowserRecordingsResult
		if r, err = call.session.Recordings(ctx); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Recordings{Recordings: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Downloads:
		resp.Result = &leapmuxv1.InspectBrowserResponse_Downloads{Downloads: call.session.Downloads()}
	default:
		sendInvalidArgument(sender, "the request has no query")
		return
	}
	if err != nil {
		call.sendError(sender, err)
		return
	}
	if target == nil {
		target = targetInfo(call.session, pageID)
	}
	resp.Target = target
	call.respond(sender, resp)
}

// inspectAfterOpen opens the session before the inspection selects its page.
func inspectAfterOpen[T any](ctx context.Context, session browserSession, inspect func() (T, *leapmuxv1.BrowserTargetInfo, error)) (T, *leapmuxv1.BrowserTargetInfo, error) {
	if err := session.EnsureOpen(ctx); err != nil {
		var zero T
		return zero, nil, err
	}
	return inspect()
}

// openThen opens the session, then runs a read that needs its pages.
func openThen[T any](ctx context.Context, session browserSession, read func() (T, error)) (T, error) {
	if err := session.EnsureOpen(ctx); err != nil {
		var zero T
		return zero, err
	}
	return read()
}

func (svc *Service) handleActOnBrowser(ctx context.Context, caller channel.Caller, req *leapmuxv1.ActOnBrowserRequest, sender channel.ResponseWriter) {
	// An action that only the user may run is refused first, as a users-only
	// method is: an agent's window action never waits for the user's
	// admission.
	if err := browser.CheckActionActor(browserActor(caller), req); err != nil {
		sendBrowserSessionError(sender, err)
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE, summary: browser.ActionVerb(req), approvalTimeoutMs: req.GetApprovalTimeoutMs(), action: req}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	var options browser.ActionOptions
	if upload, isUpload := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Upload); isUpload && !call.actor.User {
		batch, err := svc.stageAgentUploads(ctx, caller, call.tabID, upload.Upload.GetPaths())
		if err != nil {
			call.session.LogRefusal(call.actor, req, err)
			call.sendError(sender, err)
			return
		}
		staged := proto.CloneOf(req)
		staged.GetUpload().Paths = batch.paths
		req = staged
		dispatched := false
		options.BeforeUploadDispatch = func() { dispatched = true }
		defer func() {
			if !dispatched && batch.dir != "" {
				if err := os.RemoveAll(batch.dir); err != nil {
					slog.Warn("browser: remove an unused upload batch", "dir", batch.dir, "error", err)
				}
			}
		}()
	}
	var resp *leapmuxv1.ActOnBrowserResponse
	var err error
	if call.actor.User && req.GetRecord().GetOperation() == leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START {
		unlock, allowed := svc.lockBrowserMutation(call, sender)
		if !allowed {
			return
		}
		resp, err = call.session.Act(ctx, call.actor, req, options)
		unlock()
	} else {
		resp, err = call.session.Act(ctx, call.actor, req, options)
	}
	if err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, resp)
}

func (svc *Service) handleWaitForBrowser(ctx context.Context, caller channel.Caller, req *leapmuxv1.WaitForBrowserRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ, summary: "wait", approvalTimeoutMs: req.GetApprovalTimeoutMs()}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	resp, err := call.session.Wait(ctx, req)
	if err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, resp)
}

type stagedUpload struct {
	dir   string
	paths []string
}

// stageAgentUploads checks every path before it copies any file. Each path
// must be absolute and resolve to a regular file inside the caller's working
// directory. The browser receives the copies from <DataDir>/browser/uploads/
// <tab_id>/agent/<batch>/<file>/.
func (svc *Service) stageAgentUploads(ctx context.Context, caller channel.Caller, tabID string, paths []string) (stagedUpload, error) {
	if caller.RelayWorkerID != "" {
		return stagedUpload{}, &browser.RefusedError{Message: msgRelayedUpload}
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	row, found, err := svc.readBrowserRow(ctx, caller, tabID)
	if err != nil {
		return stagedUpload{}, err
	}
	if !found {
		return stagedUpload{}, &browser.NotFoundError{Message: fmt.Sprintf("no browser tab %s", tabID)}
	}
	if !row.agentMayUse(caller.SourceTabID) {
		return stagedUpload{}, &browser.RefusedError{Message: errForeignBrowserTab}
	}
	workingDir, err := svc.callerWorkingDir(ctx, caller.SourceTabID)
	if err != nil {
		return stagedUpload{}, err
	}
	root, err := os.OpenRoot(workingDir)
	if err != nil {
		return stagedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("the working directory %s cannot be read: %v", workingDir, err)}
	}
	defer func() { _ = root.Close() }()
	sources := make([]checkedUpload, 0, len(paths))
	for _, path := range paths {
		source, err := checkUploadPath(root, path)
		if err != nil {
			return stagedUpload{}, err
		}
		sources = append(sources, source)
	}
	uploads, err := browser.TabDir(svc.DataDir, browser.TabDirUploads, tabID)
	if err != nil {
		return stagedUpload{}, err
	}
	return copyAgentUploadBatch(root, filepath.Join(uploads, "agent"), sources)
}

// copyAgentUploadBatch gives each file its own directory. The browser uses
// the basename, so files from different source directories can keep the
// same name. A failed copy discards all files in the batch.
func copyAgentUploadBatch(root *os.Root, parent string, sources []checkedUpload) (_ stagedUpload, err error) {
	copies := make([]string, 0, len(sources))
	if len(sources) == 0 {
		return stagedUpload{paths: copies}, nil
	}
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return stagedUpload{}, err
	}
	dir, err := os.MkdirTemp(parent, "batch-")
	if err != nil {
		return stagedUpload{}, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	for i, source := range sources {
		fileDir := filepath.Join(dir, strconv.Itoa(i+1))
		if err := os.Mkdir(fileDir, 0o700); err != nil {
			return stagedUpload{}, err
		}
		target := filepath.Join(fileDir, filepath.Base(source.relativePath))
		if err := copyUpload(root, source, target); err != nil {
			return stagedUpload{}, err
		}
		copies = append(copies, target)
	}
	return stagedUpload{dir: dir, paths: copies}, nil
}

// callerWorkingDir is the working directory of an agent's or terminal's tab,
// with its symbolic links resolved.
func (svc *Service) callerWorkingDir(ctx context.Context, sourceTabID string) (string, error) {
	var dir string
	if agent, err := svc.Queries.GetAgentByID(ctx, sourceTabID); err == nil {
		dir = agent.WorkingDir
	} else if terminal, err := svc.Queries.GetTerminal(ctx, sourceTabID); err == nil {
		dir = terminal.WorkingDir
	}
	if dir == "" {
		return "", &browser.RefusedError{Message: "the working directory of the calling tab is unknown, so it uploads no file"}
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", &browser.RefusedError{Message: fmt.Sprintf("the working directory %s cannot be read: %v", dir, err)}
	}
	return real, nil
}

// checkedUpload identifies the file that the service validated. The copy
// checks that the open file still has this identity and remains regular.
type checkedUpload struct {
	displayPath  string
	relativePath string
	info         os.FileInfo
}

// checkUploadPath resolves an absolute source to a path relative to the
// caller's working directory. The root checks containment again on the file
// operations that follow.
func checkUploadPath(root *os.Root, path string) (checkedUpload, error) {
	if !filepath.IsAbs(path) {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s is not an absolute path", path)}
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s cannot be read: %v", path, err)}
	}
	relativePath, err := filepath.Rel(root.Name(), real)
	if err != nil || !filepath.IsLocal(relativePath) {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s is outside the working directory %s", path, root.Name())}
	}
	info, err := root.Lstat(relativePath)
	if err != nil {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s cannot be read: %v", path, err)}
	}
	if !info.Mode().IsRegular() {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s is not a regular file", path)}
	}
	if info.Size() > maxAgentUploadBytes {
		return checkedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("%s is larger than %d MiB", path, maxAgentUploadBytes>>20)}
	}
	return checkedUpload{displayPath: path, relativePath: relativePath, info: info}, nil
}

// copyUpload opens the source relative to the caller's directory handle and
// copies only the regular file that the service checked.
func copyUpload(root *os.Root, source checkedUpload, target string) error {
	in, err := root.OpenFile(source.relativePath, agentUploadReadFlags, 0)
	if err != nil {
		return &browser.RefusedError{Message: fmt.Sprintf("%s cannot be read: %v", source.displayPath, err)}
	}
	defer func() { _ = in.Close() }()
	opened, err := in.Stat()
	if err != nil {
		return err
	}
	if !opened.Mode().IsRegular() || !os.SameFile(opened, source.info) {
		return &browser.RefusedError{Message: fmt.Sprintf("%s changed while it was uploaded", source.displayPath)}
	}
	if opened.Size() > maxAgentUploadBytes {
		return &browser.RefusedError{Message: fmt.Sprintf("%s is larger than %d MiB", source.displayPath, maxAgentUploadBytes>>20)}
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, io.LimitReader(in, maxAgentUploadBytes+1))
	closeErr := out.Close()
	if copyErr == nil && written > maxAgentUploadBytes {
		copyErr = &browser.RefusedError{Message: fmt.Sprintf("%s is larger than %d MiB", source.displayPath, maxAgentUploadBytes>>20)}
	}
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(target)
		return errors.Join(copyErr, closeErr)
	}
	return nil
}

// ---- SetBrowserControl, BindBrowserTab, SendBrowserInput ---------------------

func (svc *Service) handleSetBrowserControl(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetBrowserControlRequest, sender channel.ResponseWriter) {
	switch req.GetController() {
	case leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT:
	default:
		sendInvalidArgument(sender, "the controller must be USER or AGENT")
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "take control"}, sender)
	if !ok {
		return
	}
	defer call.release()
	unlock, allowed := svc.lockBrowserMutation(call, sender)
	if !allowed {
		return
	}
	// Taking control cancels the agent's action in flight before the new
	// controller is published (Session.SetController).
	call.session.SetController(req.GetController())
	unlock()
	sendProtoResponse(sender, &leapmuxv1.SetBrowserControlResponse{Controller: req.GetController()})
}

func (svc *Service) handleBindBrowserTab(ctx context.Context, caller channel.Caller, req *leapmuxv1.BindBrowserTabRequest, sender channel.ResponseWriter) {
	tabID := req.GetTabId()
	if tabID == "" {
		if !svc.refuseBrowsersDisabled(sender) {
			sendInvalidArgument(sender, msgBrowserTabNeeded)
		}
		return
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	row, found, err := svc.readBrowserRow(ctx, caller, tabID)
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	if found && refuseArchivedWrite(sender, leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, row.row.WorkspaceArchived, "browser tab") {
		return
	}
	if svc.refuseBrowsersDisabled(sender) {
		return
	}
	if !found {
		sendNotFoundError(sender, fmt.Sprintf("no browser tab %s", tabID))
		return
	}
	if err := svc.checkBrowserClosing(ctx, caller.UserID, tabID); err != nil {
		sendBrowserCallError(sender, err)
		return
	}
	agentID := req.GetAgentId()
	if agentID != "" {
		// The agent may run on another Worker of the user.
		if err := svc.checkBrowserBinding(ctx, "agent_id", agentID); err != nil {
			sendBrowserError(sender, err)
			return
		}
	}
	// The row is the binding's one source: it is written first, and the
	// session copies it.
	err = svc.updateBrowserPayloadLocked(ctx, caller.UserID, tabID, func(p *leapmuxv1.BrowserTabPayload) bool {
		if p.GetBoundAgentId() == agentID {
			return false
		}
		p.BoundAgentId = agentID
		return true
	}, func() {
		svc.browserTabs.cancelUses(caller.UserID, tabID, errBrowserAccessRevoked, func(use *browserUse) bool {
			return !use.actor.UsesAccountTabs() && use.actor.AgentTabID != row.payload.GetOwnerTabId() && use.actor.AgentTabID != agentID
		})
		if session := svc.registeredBrowserSession(caller.UserID, tabID); session != nil {
			session.SetBoundAgent(agentID)
		}
	})
	if errors.Is(err, errBrowserTabGone) {
		sendNotFoundError(sender, fmt.Sprintf("no browser tab %s", tabID))
		return
	}
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	sendProtoResponse(sender, &leapmuxv1.BindBrowserTabResponse{})
}

func (svc *Service) handleSendBrowserInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.SendBrowserInputRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "send input"}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	if err := call.session.ApplyInput(ctx, req.GetViewerId(), req.GetSeq(), req.GetEvents()); err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, &leapmuxv1.SendBrowserInputResponse{})
}

// ---- SetBrowserPicker ------------------------------------------------------------

// handleSetBrowserPicker turns the picker on or off. It is a user's method
// (SCOPE_BROWSER_CONTROL); the activation takes control from the agents for
// the pick when they control.
func (svc *Service) handleSetBrowserPicker(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetBrowserPickerRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "select element"}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	if err := call.session.SetPicker(ctx, req.GetActive(), req.GetActivationId()); err != nil {
		call.sendError(sender, err)
		return
	}
	call.respond(sender, &leapmuxv1.SetBrowserPickerResponse{})
}

// ---- OpenBrowserCdpEndpoint, SetBrowserRawCdp ---------------------------------

// handleOpenBrowserCdpEndpoint returns a URL of the tab's raw CDP endpoint.
// It opens the session first, so a Worker that cannot run a browser answers
// now and not when the client connects. The session refuses it unless the
// user allowed raw CDP for the tab, and while the user controls.
func (svc *Service) handleOpenBrowserCdpEndpoint(ctx context.Context, caller channel.Caller, req *leapmuxv1.OpenBrowserCdpEndpointRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE, summary: "cdp", approvalTimeoutMs: req.GetApprovalTimeoutMs()}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	resp, err := openThen(ctx, call.session, func() (*leapmuxv1.OpenBrowserCdpEndpointResponse, error) {
		unlock := svc.browserTabs.lock(call.tabID)
		defer unlock()
		svc.browserPolicyMu.Lock()
		defer svc.browserPolicyMu.Unlock()
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		if svc.agentBrowsersOff(call.actor) {
			return nil, &browser.RefusedError{Message: browser.MsgAgentBrowsersOff}
		}
		return call.session.OpenCDPEndpoint(call.actor)
	})
	if err != nil {
		call.sendError(sender, err)
		return
	}
	resp.Target = targetInfo(call.session, "")
	call.respond(sender, resp)
}

// handleSetBrowserRawCdp allows or forbids raw CDP for a tab. It is a user's
// method (SCOPE_BROWSER_CONTROL), so the registrar refuses an agent before
// it runs. Forbidding it closes the tab's endpoint and its clients.
func (svc *Service) handleSetBrowserRawCdp(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetBrowserRawCdpRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_CONTROL, summary: "allow raw CDP"}, sender)
	if !ok {
		return
	}
	defer call.release()
	unlock, allowed := svc.lockBrowserMutation(call, sender)
	if !allowed {
		return
	}
	call.session.SetRawCDP(req.GetAllowed())
	unlock()
	sendProtoResponse(sender, &leapmuxv1.SetBrowserRawCdpResponse{})
}

// ---- ListBrowserTabs ----------------------------------------------------------

func (svc *Service) handleListBrowserTabs(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListBrowserTabsRequest, sender channel.ResponseWriter) {
	if req.TabId != nil {
		call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{
			tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
			summary: "page list", approvalTimeoutMs: req.GetApprovalTimeoutMs(),
		}, sender)
		if ok {
			defer call.release()
			call.respond(sender, &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{
				browserTabSummary(call.stored, call.session),
			}})
		}
		return
	}
	actor := browserActor(caller)
	if svc.refuseBrowsersDisabled(sender) || svc.refuseAgentBrowsersOff(actor, sender) {
		return
	}
	owner, ownerOK := userid.OwnerFilter(caller.UserID)
	if !ownerOK {
		// A caller with no user owns no tab.
		sendProtoResponse(sender, &leapmuxv1.ListBrowserTabsResponse{})
		return
	}
	rows, err := svc.Queries.ListWorkerTabPayloadsByUserAndType(ctx, db.ListWorkerTabPayloadsByUserAndTypeParams{
		UserID:  owner,
		TabType: int64(leapmuxv1.TabType_TAB_TYPE_BROWSER),
	})
	if err != nil {
		sendInternalError(sender, err.Error())
		return
	}
	resp := &leapmuxv1.ListBrowserTabsResponse{}
	for _, row := range rows {
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			slog.Warn("browser: skip an unreadable tab row", "tab_id", row.TabID, "error", err)
			continue
		}
		stored := browserRow{row: row, payload: payload.GetBrowser()}
		if !actor.UsesAccountTabs() && !stored.agentMayUse(actor.AgentTabID) {
			continue
		}
		if summary := svc.discoverBrowserTab(ctx, caller, actor, stored); summary != nil {
			resp.Tabs = append(resp.Tabs, summary)
		}
	}
	sendProtoResponse(sender, resp)
}

// discoverBrowserTab checks an agent's current binding under the tab lock
// before it reads live page data. The list's row may predate a rebind.
func (svc *Service) discoverBrowserTab(ctx context.Context, caller channel.Caller, actor browser.Actor, stored browserRow) *leapmuxv1.BrowserTabSummary {
	if !actor.UsesAccountTabs() {
		unlock := svc.browserTabs.lock(stored.row.TabID)
		defer unlock()
		current, found, err := svc.readBrowserRow(ctx, caller, stored.row.TabID)
		if err != nil {
			slog.Warn("browser: read a tab during discovery", "tab_id", stored.row.TabID, "error", err)
			return nil
		}
		if !found || !current.agentMayUse(actor.AgentTabID) || svc.agentBrowsersOff(actor) {
			return nil
		}
		stored = current
	}
	session := svc.registeredBrowserSession(caller.UserID, stored.row.TabID)
	if !svc.browserPageMetadataVisible(actor, session) {
		return &leapmuxv1.BrowserTabSummary{
			TabId: stored.row.TabID, OwnerTabId: stored.payload.GetOwnerTabId(), BoundAgentId: stored.payload.GetBoundAgentId(),
		}
	}
	return browserTabSummary(stored, session)
}

// browserPageMetadataVisible checks OPEN admission after the caller has
// passed the tab's ownership and policy checks. It starts no session.
func (svc *Service) browserPageMetadataVisible(actor browser.Actor, session browserSession) bool {
	return actor.UsesAccountTabs() || svc.browserPolicy.Get() != leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK ||
		(session != nil && session.AgentAdmitted(actor.AgentTabID))
}

// browserPayloadVisible applies browser admission to private payload reads.
// An event may still be queued after the user changes a binding or closes the
// tab, so check the current row before sending that event to an agent.
func (svc *Service) browserPayloadVisible(ctx context.Context, caller channel.Caller, tabID string, payload *leapmuxv1.BrowserTabPayload) bool {
	actor := browserActor(caller)
	if payload == nil || actor.UsesAccountTabs() {
		return true
	}
	if !svc.BrowserEnabled || svc.Browsers == nil || !(browserRow{payload: payload}).agentMayUse(actor.AgentTabID) {
		return false
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	current, found, err := svc.readBrowserRow(ctx, caller, tabID)
	if err != nil || !found || !proto.Equal(payload, current.payload) || svc.agentBrowsersOff(actor) {
		return false
	}
	return svc.browserPageMetadataVisible(actor, svc.registeredBrowserSession(caller.UserID, tabID))
}

// browserTabSummary describes a tab: its row, and its session's live state
// when one is registered. A tab with no session is SUSPENDED: it opens at its
// stored URL on its next use.
func browserTabSummary(stored browserRow, session browserSession) *leapmuxv1.BrowserTabSummary {
	p := stored.payload
	summary := &leapmuxv1.BrowserTabSummary{
		TabId:        stored.row.TabID,
		OwnerTabId:   p.GetOwnerTabId(),
		BoundAgentId: p.GetBoundAgentId(),
		Status:       leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED,
		Controller:   leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER,
		Url:          p.GetUrl(),
		Title:        p.GetTitle(),
	}
	if p.GetOwnerTabId() != "" {
		summary.Controller = leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT
	}
	if session == nil {
		return summary
	}
	state := session.State()
	summary.Status = state.GetStatus()
	summary.Controller = state.GetController()
	summary.Pages = state.GetPages()
	summary.ActivePageId = state.GetActivePageId()
	for _, page := range state.GetPages() {
		if page.GetPageId() == state.GetActivePageId() {
			summary.Url = page.GetUrl()
			summary.Title = page.GetTitle()
			return summary
		}
	}
	if url := session.URL(); url != summary.Url {
		summary.Url = url
		summary.Title = ""
	}
	return summary
}

// ---- ListBrowserProfiles, DeleteBrowserProfile ---------------------------------

// handleListBrowserProfiles lists the Worker's named profiles.
func (svc *Service) handleListBrowserProfiles(_ context.Context, caller channel.Caller, _ *leapmuxv1.ListBrowserProfilesRequest, sender channel.ResponseWriter) {
	if svc.refuseBrowsersDisabled(sender) || svc.refuseAgentBrowsersOff(browserActor(caller), sender) {
		return
	}
	names, err := svc.Browsers.ListProfiles()
	if err != nil {
		sendBrowserSessionError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.ListBrowserProfilesResponse{Profiles: names})
}

// handleDeleteBrowserProfile deletes a named profile and its sign-ins. It is
// a user's method (SCOPE_BROWSER_CONTROL). A profile is in use while any
// BROWSER tab's payload names it, whether or not its session is registered or
// its process runs; the manager checks that and removes the directory under
// one lock, which every start of a profile's process takes too.
func (svc *Service) handleDeleteBrowserProfile(ctx context.Context, _ channel.Caller, req *leapmuxv1.DeleteBrowserProfileRequest, sender channel.ResponseWriter) {
	if svc.refuseBrowsersDisabled(sender) {
		return
	}
	name := req.GetProfile()
	svc.browserTabs.profileRegistration.Lock()
	defer svc.browserTabs.profileRegistration.Unlock()
	err := svc.Browsers.DeleteProfile(name, func() (bool, error) {
		return svc.browserProfileInUse(ctx, name, "", "")
	})
	if err != nil {
		sendBrowserSessionError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.DeleteBrowserProfileResponse{})
}

// ---- WatchBrowser ---------------------------------------------------------------

// browserWatch is the controller of one WatchBrowser stream. Its client
// frames carry the newest view size and acknowledgement; OnClientFrame
// stores them and signals the stream goroutine, and never blocks: it runs on
// the channel's receive path.
type browserWatch struct {
	ctx     context.Context
	cancel  context.CancelFunc
	view    atomic.Pointer[browser.ViewSize]
	ack     atomic.Uint64
	sending atomic.Pointer[browserSentFrames]
	notify  chan struct{}
}

func (w *browserWatch) OnClientFrame(payload []byte) {
	var req leapmuxv1.WatchBrowserRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		slog.Warn("WatchBrowser: dropping an undecodable frame", "error", err)
		return
	}
	if req.GetView() != nil {
		view := viewSizeOf(req.GetView())
		w.view.Store(&view)
	}
	seq := req.GetAckFrameSeq()
	if sent := w.sending.Load(); seq != 0 && sent != nil && (seq == sent.latest || seq == sent.previous) {
		for {
			current := w.ack.Load()
			if seq <= current || w.ack.CompareAndSwap(current, seq) {
				break
			}
		}
	}
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

// The viewer gives the stream at most two frames awaiting an acknowledgement.
type browserSentFrames struct {
	latest, previous uint64
}

func (w *browserWatch) rememberSentFrame(seq uint64) {
	sent := browserSentFrames{latest: seq}
	if previous := w.sending.Load(); previous != nil {
		sent.previous = previous.latest
	}
	w.sending.Store(&sent)
}

func (w *browserWatch) OnCancel() { w.cancel() }

func viewSizeOf(v *leapmuxv1.BrowserViewSize) browser.ViewSize {
	return browser.ViewSize{Width: int(v.GetWidth()), Height: int(v.GetHeight()), DPR: v.GetDevicePixelRatio()}
}

// handleWatchBrowser streams the tab's state, then each change of it, the
// screencast frames of its active page, and each new pick. The stream holds the session, so
// the idle stop waits for it, and it opens the session, so a watched tab
// starts its browser.
func (svc *Service) handleWatchBrowser(ctx context.Context, caller channel.Caller, req *leapmuxv1.WatchBrowserRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ, summary: "watch"}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	streamCtx, cancel := context.WithCancel(call.ctx)
	defer cancel()
	sender = browserWatchSender{ResponseWriter: sender, ctx: streamCtx}
	w := &browserWatch{ctx: streamCtx, cancel: cancel, notify: make(chan struct{}, 1)}
	initial := viewSizeOf(req.GetView())
	w.view.Store(&initial)
	unbind, bound := sender.BindStream(w)
	if !bound {
		sendFailedPrecondition(sender, msgStreamUnavailable)
		return
	}
	defer unbind()
	viewer := call.session.Watch(initial)
	defer viewer.Close()
	changes, unsubscribe := call.session.Subscribe()
	defer unsubscribe()
	picks, unsubscribePicks := call.session.SubscribePicks()
	defer unsubscribePicks()
	if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_State{State: call.session.State()}}) {
		return
	}
	var opening sync.WaitGroup
	opening.Go(func() {
		// A failure shows in the state, which the stream sends.
		_ = call.session.EnsureOpen(streamCtx)
	})
	defer func() {
		cancel()
		opening.Wait()
	}()
	lastView := initial
	var lastAck, lastSent, discardedSeq, sentBeforeDiscard uint64
	discard := func(seq uint64) {
		if lastSent <= lastAck {
			viewer.Ack(seq)
			return
		}
		// The viewer acknowledges cumulatively. Release this frame only
		// after the client has acknowledged earlier delivered frames.
		discardedSeq, sentBeforeDiscard = seq, lastSent
	}
	frames := viewer.Frames()
	for {
		select {
		case <-streamCtx.Done():
			_ = sender.SendStream(&leapmuxv1.InnerStreamMessage{End: true})
			return
		case <-changes:
			if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_State{State: call.session.State()}}) {
				return
			}
		case pick := <-picks:
			if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_Pick{Pick: pick}}) {
				return
			}
		case <-w.notify:
			if view := *w.view.Load(); view != lastView {
				lastView = view
				viewer.Resize(view)
			}
			if seq := w.ack.Load(); seq > lastAck {
				lastAck = seq
				if discardedSeq != 0 && seq >= sentBeforeDiscard {
					seq = max(seq, discardedSeq)
					discardedSeq = 0
				}
				viewer.Ack(seq)
			}
		case frame, open := <-frames:
			if !open {
				// The session closed: its tab is gone.
				_ = sender.SendStream(&leapmuxv1.InnerStreamMessage{End: true})
				return
			}
			raw, err := proto.Marshal(&leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_Frame{Frame: frame}})
			if err != nil {
				discard(frame.GetSeq())
				continue
			}
			if budget := sender.MaxPayloadBudget(); budget != 0 && len(raw) > budget {
				// A frame that the channel cannot carry is dropped and
				// acknowledged, so the next frame can follow.
				slog.Debug("WatchBrowser: dropping a frame larger than the channel's budget", "bytes", len(raw), "budget", budget)
				discard(frame.GetSeq())
				continue
			}
			// Record the sequence before handing the frame to the transport.
			// An acknowledgement can arrive before SendStream returns.
			lastSent = frame.GetSeq()
			w.rememberSentFrame(lastSent)
			if sender.SendStream(&leapmuxv1.InnerStreamMessage{Payload: raw}) != nil {
				return
			}
		}
	}
}

// sendBrowserEvent sends one event of a WatchBrowser stream, and reports
// whether the stream can go on.
func sendBrowserEvent(sender channel.ResponseWriter, event *leapmuxv1.BrowserEvent) bool {
	raw, err := proto.Marshal(event)
	if err != nil {
		_ = sender.SendStream(channelwire.NewStreamError(int32(codes.Internal), "could not encode a browser event"))
		return false
	}
	return sender.SendStream(&leapmuxv1.InnerStreamMessage{Payload: raw}) == nil
}
