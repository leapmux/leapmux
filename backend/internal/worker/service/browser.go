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
	"github.com/leapmux/leapmux/internal/util/regularfile"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/artifact"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

const (
	// maxAgentUploadBytes caps one file that an agent uploads to a page.
	maxAgentUploadBytes = 64 << 20
	// maxAgentUploadFiles caps the number of files in one agent upload batch.
	maxAgentUploadFiles = 32
	// maxAgentUploadTotalBytes caps the combined size of one agent upload batch.
	maxAgentUploadTotalBytes = 128 << 20

	msgBrowsersDisabled  = "browsers are disabled on this Worker"
	msgNoDefaultBrowser  = "this tab owns no browser tab and is bound to none; run `leapmux browser open <url>`"
	msgBrowserTabNeeded  = "tab_id is required"
	msgRelayedUpload     = "upload from the Worker that hosts the browser tab"
	msgStreamUnavailable = "stream binding unavailable"
)

// registerBrowserHandlers registers WorkerBrowserService. Every method is
// owner-only. User controls also require a direct account caller.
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
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure, dispatchTracked, svc.handleOpenBrowserCdpEndpoint)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceCheckBrowserCloseProcedure, dispatchTracked, svc.handleCheckBrowserClose)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserReportProcedure, dispatchTracked, svc.handleCaptureBrowserReport)
	registerOwnerGuarded(o, leapmuxv1connect.WorkerBrowserServiceCaptureBrowserViewportMatrixProcedure, dispatchTracked, svc.handleCaptureBrowserViewportMatrix)
	registerBrowserEvidenceHandlers(o, svc)
	registerBrowserProfileHandlers(o, svc)
}

// browserActor derives the controller role from the authenticated caller.
func browserActor(caller channel.Caller) browser.Actor {
	return browser.Actor{User: caller.IsDirectAccount(), AgentTabID: caller.SourceTabID}
}

// browserCall is a call that resolved its tab.
type browserCall struct {
	ctx                       context.Context
	release                   func()
	owner                     userid.UserID
	actor                     browser.Actor
	tabID                     string
	session                   browserSession
	stored                    browserRow
	expectedProfileAgent      string
	expectedProfileGeneration string
	profileName               string
}

func (c *browserCall) state() *leapmuxv1.BrowserState {
	state := c.session.State()
	state.ProfileName = c.profileName
	return state
}

// browserRow is a BROWSER tab's stored row, decoded.
type browserRow struct {
	row     db.WorkerTabPayload
	payload *leapmuxv1.BrowserTabPayload
}

// matchesAgent reports whether this tab is a candidate for an agent's default.
// An empty tab id matches no row, and an empty owner or binding matches no
// agent.
func (r browserRow) matchesAgent(agentTabID string) bool {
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
		stored := browserRow{row: row, payload: payload.GetBrowser()}
		if stored.matchesAgent(caller.SourceTabID) && (stored.payload.GetProfileId() == "" || svc.browserProfileAccess(caller, stored) != nil) {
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
	// action can request an explicit result for a missing default tab.
	action *leapmuxv1.ActOnBrowserRequest
}

// resolveBrowserCall finds the requested or default tab and checks whether the
// call context has already been canceled.
func (svc *Service) resolveBrowserCall(ctx context.Context, caller channel.Caller, call browserCallRequest, sender channel.ResponseWriter) (*browserCall, bool) {
	resolved, ok := svc.resolveBrowserTab(ctx, caller, call.tabID, call.scope, sender)
	if !ok {
		return nil, false
	}
	if cause := context.Cause(resolved.ctx); cause != nil {
		if !resolved.actor.User && call.action != nil {
			resolved.session.LogRefusal(resolved.actor, call.action, cause)
		}
		sendBrowserError(sender, cause)
		resolved.release()
		return nil, false
	}
	return resolved, true
}

var errNoDefaultBrowser = browserRefusalWithReason(codes.NotFound, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_NO_DEFAULT_BROWSER, msgNoDefaultBrowser)

// readAndValidateBrowserRowLocked loads and checks one BROWSER tab row under
// the caller's held browserTabs.lock so resolveBrowserTabCore and
// handleBindBrowserTab enforce identical guards and error domains.
func (svc *Service) readAndValidateBrowserRowLocked(
	ctx context.Context,
	caller channel.Caller,
	tabID string,
	scope leapmuxv1.Scope,
	refuseArchivedRead bool,
	checkRoutingScope bool,
	notFoundFormat string,
) (browserRow, bool, error) {
	row, found, err := svc.readBrowserRow(ctx, caller, tabID)
	if err != nil {
		return browserRow{}, false, err
	}
	if checkRoutingScope && found && scope == leapmuxv1.Scope_SCOPE_BROWSER_WRITE && row.payload.GetNetworkWorkerId() != "" && !caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) {
		return browserRow{}, false, browserRefusal(codes.PermissionDenied, "driving a browser tab routed through another Worker's network needs the tunnel:open permission")
	}
	if found && row.row.WorkspaceArchived && (scope == leapmuxv1.Scope_SCOPE_BROWSER_WRITE || refuseArchivedRead) {
		return browserRow{}, false, errBrowserArchived
	}
	if !svc.BrowserEnabled || svc.Browsers == nil {
		return browserRow{}, false, browserRefusal(codes.FailedPrecondition, msgBrowsersDisabled)
	}
	if !found {
		return browserRow{}, false, browserRefusal(codes.NotFound, notFoundFormat, tabID)
	}
	closing, pendingCreation, err := svc.tabCreationStatus(ctx, &svc.browserTabs.tabLifetime, caller.UserID, tabID)
	if err != nil {
		return browserRow{}, false, err
	}
	if closing {
		return browserRow{}, false, errBrowserClosing
	}
	return row, pendingCreation, nil
}

// resolveBrowserTabCore finds an account-owned browser tab and registers its
// session under the tab lock, returning pure errors so both WorkerBrowserService
// and WorkerArtifactService share one SessionKey construction and authorization
// path. Returns (call, workingDir, nil) on success.
func (svc *Service) resolveBrowserTabCore(ctx context.Context, caller channel.Caller, tabID string, scope leapmuxv1.Scope, refuseArchivedRead bool) (*browserCall, string, error) {
	actor := browserActor(caller)
	if tabID == "" {
		if actor.User {
			if !svc.BrowserEnabled || svc.Browsers == nil {
				return nil, "", browserRefusal(codes.FailedPrecondition, msgBrowsersDisabled)
			}
			return nil, "", browserRefusal(codes.InvalidArgument, msgBrowserTabNeeded)
		}
		id, found, err := svc.defaultBrowserTab(ctx, caller)
		if err != nil {
			return nil, "", err
		}
		if !found {
			if !svc.BrowserEnabled || svc.Browsers == nil {
				return nil, "", browserRefusal(codes.FailedPrecondition, msgBrowsersDisabled)
			}
			return nil, "", errNoDefaultBrowser
		}
		tabID = id
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	row, pendingCreation, err := svc.readAndValidateBrowserRowLocked(
		ctx, caller, tabID, scope, refuseArchivedRead, true,
		"no browser tab %s; run `leapmux browser open <url>`",
	)
	if err != nil {
		return nil, "", err
	}
	var grant context.Context
	if row.payload.GetProfileId() != "" && !svc.isBrowserProfileOwner(caller) {
		grant = svc.browserProfileAccess(caller, row)
		if grant == nil {
			return nil, "", errBrowserProfileAccess
		}
	}
	var profileName string
	if profileID := row.payload.GetProfileId(); profileID != "" {
		ownerID, ok := userid.OwnerFilter(caller.UserID)
		if !ok {
			return nil, "", browserRefusal(codes.PermissionDenied, browserProfileOwnerRequired)
		}
		profile, err := svc.Queries.GetBrowserProfile(ctx, db.GetBrowserProfileParams{ID: profileID, OwnerUserID: ownerID})
		if err != nil {
			return nil, "", browserProfileWriteError(err)
		}
		profileName = profile.Name
	}
	var docs *browser.DocumentStore
	if row.payload.GetOffline() && svc.DataDir != "" {
		docs, err = browser.NewDocumentStore(svc.DataDir, tabID)
		if err != nil {
			return nil, "", err
		}
	}
	session, err := svc.Browsers.Session(ctx, browser.SessionKey{
		UserID:          caller.UserID,
		TabID:           tabID,
		URL:             row.payload.GetUrl(),
		OwnerTabID:      row.payload.GetOwnerTabId(),
		NetworkWorkerID: row.payload.GetNetworkWorkerId(),
		WorkingDir:      row.row.WorkingDir,
		Restored:        row.row.CreatedAt.Before(svc.startedAt),
		Offline:         row.payload.GetOffline(),
		Documents:       docs,
		ProfileID:       row.payload.GetProfileId(),
		BoundAgentID:    profileBoundAgent(row.payload),
	})
	if err != nil {
		return nil, "", err
	}
	if !browserSessionOwnedBy(session, caller.UserID) {
		return nil, "", browserRefusal(codes.NotFound, "browser tab not found")
	}
	if _, known := svc.browserTabs.knownPage(tabID); !known {
		svc.browserTabs.rememberPage(tabID, browser.TabPageMetadata{
			URL:   row.payload.GetUrl(),
			Title: row.payload.GetTitle(),
		}, row.payload.GetOffline())
	}
	if !row.row.WorkspaceArchived && !pendingCreation {
		svc.browserTabs.rememberInput(tabID, tabInputMeta{
			owner:    caller.UserID,
			routed:   row.payload.GetNetworkWorkerId() != "",
			profiled: row.payload.GetProfileId() != "",
		})
	}
	callCtx, release := svc.browserTabs.beginUse(ctx, tabID, tabUse{
		owner:           caller.UserID,
		delegated:       !caller.IsDirectAccount(),
		cancelOnArchive: scope != leapmuxv1.Scope_SCOPE_BROWSER_READ || refuseArchivedRead,
	})
	if grant != nil {
		var cancel context.CancelCauseFunc
		callCtx, cancel = context.WithCancelCause(callCtx)
		stop := context.AfterFunc(grant, func() { cancel(errBrowserProfileAccess) })
		if grant.Err() != nil {
			cancel(errBrowserProfileAccess)
		}
		releaseUse := release
		release = func() {
			stop()
			cancel(nil)
			releaseUse()
		}
	}
	return &browserCall{ctx: callCtx, release: release, owner: caller.UserID, actor: actor, tabID: tabID, session: session, stored: row, profileName: profileName}, row.row.WorkingDir, nil
}

// resolveBrowserTab finds an account-owned browser tab and registers its
// session under the tab lock.
func (svc *Service) resolveBrowserTab(ctx context.Context, caller channel.Caller, tabID string, scope leapmuxv1.Scope, sender channel.ResponseWriter) (*browserCall, bool) {
	call, _, err := svc.resolveBrowserTabCore(ctx, caller, tabID, scope, false)
	if err != nil {
		sendBrowserError(sender, err)
		return nil, false
	}
	return call, true
}

// resolveBrowserTabForArtifactCapture resolves a local browser tab for
// Worker-local artifact publication, refusing relayed callers and archived
// workspaces before any Chromium launch.
func (svc *Service) resolveBrowserTabForArtifactCapture(ctx context.Context, caller channel.Caller, tabID string, scope leapmuxv1.Scope) (*browserCall, string, error) {
	if caller.RelayWorkerID != "" {
		return nil, "", browserRefusal(codes.PermissionDenied, "publishing a browser capture requires the Worker that hosts the browser tab")
	}
	return svc.resolveBrowserTabCore(ctx, caller, tabID, scope, true)
}

// refuseBrowsersDisabled answers when the Worker runs no browsers, and
// reports whether it answered.
func (svc *Service) refuseBrowsersDisabled(sender channel.ResponseWriter) bool {
	if svc.BrowserEnabled && svc.Browsers != nil {
		return false
	}
	sendBrowserError(sender, browserRefusal(codes.FailedPrecondition, msgBrowsersDisabled))
	return true
}

// browserErrorCode maps an error of a session to its status code:
//   - InvalidArgument: an invalid argument or disallowed URL
//   - NotFound: a stale or unknown ref, or another missing object
//   - PermissionDenied: an action that only the user may run
//   - FailedPrecondition: a refusal by the controller, ownership, an open
//     dialog, or a limit
//   - Unavailable: a Worker that cannot run a browser, or a network Worker
//     that the tab's route cannot reach
//   - Aborted: an action that ran and failed
func browserErrorCode(err error) codes.Code {
	var (
		argument      *browser.ArgumentError
		artifactInput *artifact.InputError
		notFound      *browser.NotFoundError
		forbidden     *browser.ForbiddenError
		refused       *browser.RefusedError
		limit         *browser.LimitError
		unavailable   *browser.UnavailableError
		route         *browser.RouteError
		action        *browser.ActionError
	)
	switch {
	case errors.As(err, &argument), errors.As(err, &artifactInput), errors.Is(err, browser.ErrURLNotAllowed):
		return codes.InvalidArgument
	case errors.As(err, &forbidden), errors.As(err, &route) && route.Refused():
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
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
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
	case *leapmuxv1.InspectBrowserRequest_TextInputAt:
		var acceptsText bool
		if acceptsText, target, err = call.session.TextInputAt(ctx, pageID, q.TextInputAt); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_TextInputAt{TextInputAt: acceptsText}
		}
	case *leapmuxv1.InspectBrowserRequest_Snapshot:
		var r *leapmuxv1.BrowserSnapshotResult
		if r, target, err = call.session.Snapshot(ctx, pageID, q.Snapshot); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Snapshot{Snapshot: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Find:
		var r *leapmuxv1.BrowserFindResult
		if r, target, err = call.session.Find(ctx, pageID, q.Find); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Find{Find: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Screenshot:
		var r *leapmuxv1.BrowserScreenshotResult
		if r, target, err = call.session.Screenshot(ctx, pageID, q.Screenshot, call.actor); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Screenshot{Screenshot: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Console:
		var r *leapmuxv1.BrowserConsoleResult
		if r, target, err = call.session.Console(ctx, pageID, call.actor.CallerKey(), q.Console); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_Console{Console: r}
		}
	case *leapmuxv1.InspectBrowserRequest_NetworkList:
		var r *leapmuxv1.BrowserNetworkListResult
		if r, target, err = call.session.NetworkList(ctx, pageID, call.actor.CallerKey(), q.NetworkList); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_NetworkList{NetworkList: r}
		}
	case *leapmuxv1.InspectBrowserRequest_NetworkGet:
		var r *leapmuxv1.BrowserNetworkGetResult
		if r, target, err = call.session.NetworkGet(ctx, pageID, q.NetworkGet); err == nil {
			resp.Result = &leapmuxv1.InspectBrowserResponse_NetworkGet{NetworkGet: r}
		}
	case *leapmuxv1.InspectBrowserRequest_Read:
		var r *leapmuxv1.BrowserReadResult
		if r, target, err = call.session.Read(ctx, pageID, q.Read, call.actor); err == nil {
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
		resp.Result = &leapmuxv1.InspectBrowserResponse_Recordings{Recordings: call.session.Recordings()}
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

func (svc *Service) handleActOnBrowser(ctx context.Context, caller channel.Caller, req *leapmuxv1.ActOnBrowserRequest, sender channel.ResponseWriter) {
	// Opening a native window requires a direct account caller.
	if err := browser.CheckActionActor(browserActor(caller), req); err != nil {
		sendBrowserError(sender, err)
		return
	}
	// Uploading files from the Worker's filesystem reads host files, so it
	// escalates to file:read beyond browser:write (unlike ProvideBrowserFiles,
	// which carries the file bytes inline from the caller).
	if _, isUpload := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Upload); isUpload && !caller.Allows(leapmuxv1.Scope_SCOPE_FILE_READ) {
		sendPermissionDenied(sender, "uploading files from a Worker needs the file:read permission")
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE, action: req}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	var options browser.ActionOptions
	if upload, isUpload := req.GetAction().(*leapmuxv1.ActOnBrowserRequest_Upload); isUpload && !call.actor.User {
		if call.session.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
			err := &browser.RefusedError{Message: "the user controls this browser tab"}
			call.session.LogRefusal(call.actor, req, err)
			call.sendError(sender, err)
			return
		}
		batch, err := svc.stageAgentUploads(ctx, caller, call, upload.Upload.GetPaths())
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
	if req.GetRecord().GetOperation() == leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START {
		endMutation, mutErr := svc.beginBrowserMutation(call)
		if mutErr != nil {
			if !call.actor.User {
				call.session.LogRefusal(call.actor, req, mutErr)
			}
			call.sendError(sender, mutErr)
			return
		}
		resp, err = call.session.Act(ctx, call.actor, req, options)
		endMutation()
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
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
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
func (svc *Service) stageAgentUploads(ctx context.Context, caller channel.Caller, call *browserCall, paths []string) (stagedUpload, error) {
	if caller.RelayWorkerID != "" {
		return stagedUpload{}, &browser.RefusedError{Message: msgRelayedUpload}
	}
	if len(paths) > maxAgentUploadFiles {
		return stagedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("an upload batch takes at most %d files", maxAgentUploadFiles)}
	}
	if err := svc.Browsers.WaitReady(ctx); err != nil {
		return stagedUpload{}, err
	}
	unlock, err := svc.lockBrowserMutationErr(call)
	if err != nil {
		return stagedUpload{}, err
	}
	_, found, err := svc.readBrowserRow(ctx, caller, call.tabID)
	if err != nil {
		unlock()
		return stagedUpload{}, err
	}
	if !found {
		unlock()
		return stagedUpload{}, &browser.NotFoundError{Message: fmt.Sprintf("no browser tab %s", call.tabID)}
	}
	endMutation := svc.browserTabs.beginMutation(call.tabID)
	unlock()
	defer endMutation()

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
	var totalBytes int64
	for _, path := range paths {
		source, err := checkUploadPath(root, path)
		if err != nil {
			return stagedUpload{}, err
		}
		totalBytes += source.info.Size()
		if totalBytes > maxAgentUploadTotalBytes {
			return stagedUpload{}, &browser.RefusedError{Message: fmt.Sprintf("the uploaded files take more than %d MiB together", maxAgentUploadTotalBytes>>20)}
		}
		sources = append(sources, source)
	}
	uploads, err := browser.TabDir(svc.DataDir, browser.TabDirUploads, call.tabID)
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
	remaining := int64(maxAgentUploadTotalBytes)
	for i, source := range sources {
		fileDir := filepath.Join(dir, strconv.Itoa(i+1))
		if err := os.Mkdir(fileDir, 0o700); err != nil {
			return stagedUpload{}, err
		}
		target := filepath.Join(fileDir, filepath.Base(source.relativePath))
		written, err := copyUpload(root, source, target, remaining)
		if err != nil {
			return stagedUpload{}, err
		}
		remaining -= written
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
func copyUpload(root *os.Root, source checkedUpload, target string, remainingBatchBytes int64) (int64, error) {
	in, opened, err := regularfile.OpenIn(root, source.relativePath)
	if errors.Is(err, regularfile.ErrNotRegular) {
		return 0, &browser.RefusedError{Message: fmt.Sprintf("%s changed while it was uploaded", source.displayPath)}
	}
	if err != nil {
		return 0, &browser.RefusedError{Message: fmt.Sprintf("%s cannot be read: %v", source.displayPath, err)}
	}
	defer func() { _ = in.Close() }()
	if !os.SameFile(opened, source.info) {
		return 0, &browser.RefusedError{Message: fmt.Sprintf("%s changed while it was uploaded", source.displayPath)}
	}
	if opened.Size() > maxAgentUploadBytes {
		return 0, &browser.RefusedError{Message: fmt.Sprintf("%s is larger than %d MiB", source.displayPath, maxAgentUploadBytes>>20)}
	}
	if opened.Size() > remainingBatchBytes {
		return 0, &browser.RefusedError{Message: fmt.Sprintf("the uploaded files take more than %d MiB together", maxAgentUploadTotalBytes>>20)}
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	limit := min(int64(maxAgentUploadBytes), remainingBatchBytes)
	written, copyErr := io.Copy(out, io.LimitReader(in, limit+1))
	closeErr := out.Close()
	if copyErr == nil && written > limit {
		if written > maxAgentUploadBytes {
			copyErr = &browser.RefusedError{Message: fmt.Sprintf("%s is larger than %d MiB", source.displayPath, maxAgentUploadBytes>>20)}
		} else {
			copyErr = &browser.RefusedError{Message: fmt.Sprintf("the uploaded files take more than %d MiB together", maxAgentUploadTotalBytes>>20)}
		}
	}
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(target)
		return 0, errors.Join(copyErr, closeErr)
	}
	return written, nil
}

// ---- SetBrowserControl, BindBrowserTab, SendBrowserInput ---------------------

func (svc *Service) handleSetBrowserControl(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetBrowserControlRequest, sender channel.ResponseWriter) {
	if !requireBrowserUser(caller, sender) {
		return
	}
	switch req.GetController() {
	case leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT:
	default:
		sendInvalidArgument(sender, "the controller must be USER or AGENT")
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
	if !ok {
		return
	}
	defer call.release()
	call.expectedProfileAgent = req.GetExpectedBoundAgentId()
	call.expectedProfileGeneration = req.GetExpectedProfileSessionId()
	svc.setResolvedBrowserControl(call, caller, req.GetController(), sender)
}

func (svc *Service) setResolvedBrowserControl(call *browserCall, caller channel.Caller, controller leapmuxv1.BrowserController, sender channel.ResponseWriter) {
	unlock, allowed := svc.lockBrowserMutation(call, sender)
	if !allowed {
		return
	}
	if controller == leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT {
		current, found, err := svc.readBrowserRow(call.ctx, caller, call.tabID)
		if err == nil && (!found || current.payload.GetBoundAgentId() != call.stored.payload.GetBoundAgentId() ||
			current.payload.GetOwnerTabId() != call.stored.payload.GetOwnerTabId()) {
			err = browserRefusal(codes.FailedPrecondition, "the browser tab binding changed")
		}
		if err != nil {
			unlock()
			call.sendError(sender, err)
			return
		}
		if current.payload.GetProfileId() != "" {
			err := svc.handBackBrowserProfile(call, caller, current)
			unlock()
			if err != nil {
				call.sendError(sender, err)
				return
			}
			call.respond(sender, &leapmuxv1.SetBrowserControlResponse{Controller: controller})
			return
		}
	}
	if call.stored.payload.GetProfileId() != "" {
		svc.browserTabs.cancelUses(caller.UserID, call.tabID, errBrowserProfileAccess, func(use *tabUse) bool { return use.delegated })
	}
	// Taking control cancels the agent's action in flight before the new
	// controller is published (Session.SetController).
	call.session.SetController(controller)
	unlock()
	sendProtoResponse(sender, &leapmuxv1.SetBrowserControlResponse{Controller: controller})
}

func (svc *Service) handleBindBrowserTab(ctx context.Context, caller channel.Caller, req *leapmuxv1.BindBrowserTabRequest, sender channel.ResponseWriter) {
	if !requireBrowserUser(caller, sender) {
		return
	}
	tabID := req.GetTabId()
	if tabID == "" {
		if !svc.refuseBrowsersDisabled(sender) {
			sendBrowserError(sender, browserRefusal(codes.InvalidArgument, msgBrowserTabNeeded))
		}
		return
	}
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	row, _, err := svc.readAndValidateBrowserRowLocked(
		ctx, caller, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, false, false, "no browser tab %s",
	)
	if err != nil {
		sendBrowserError(sender, err)
		return
	}
	if row.payload.GetProfileId() != "" && !svc.isBrowserProfileOwner(caller) {
		sendBrowserError(sender, browserRefusal(codes.PermissionDenied, browserProfileOwnerRequired))
		return
	}
	agentID := req.GetAgentId()
	var profiled bool
	if svc.beforeBrowserBindingWriteFn != nil {
		svc.beforeBrowserBindingWriteFn(tabID)
	}
	_, err = svc.updateBrowserPayloadLocked(ctx, caller.UserID, tabID, func(q *db.Queries, p *leapmuxv1.BrowserTabPayload) (bool, error) {
		if err := svc.checkBrowserBinding(ctx, q, caller.UserID, "agent_id", agentID); err != nil {
			return false, err
		}
		if p.GetBoundAgentId() == agentID {
			return false, nil
		}
		profiled = p.GetProfileId() != ""
		if profiled {
			if session := svc.registeredBrowserSession(caller.UserID, tabID); session != nil {
				session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
			}
			svc.browserTabs.cancelUses(caller.UserID, tabID, errBrowserProfileAccess, func(use *tabUse) bool { return use.delegated })
		}
		p.BoundAgentId = agentID
		return true, nil
	})
	if errors.Is(err, errBrowserTabGone) {
		sendBrowserError(sender, browserRefusal(codes.NotFound, "no browser tab %s", tabID))
		return
	}
	if err != nil {
		sendBrowserError(sender, err)
		return
	}
	if profiled {
		if session := svc.registeredBrowserSession(caller.UserID, tabID); session != nil {
			session.SetProfileBinding(agentID)
		}
	}
	sendProtoResponse(sender, &leapmuxv1.BindBrowserTabResponse{})
}

func (svc *Service) resolveFastBrowserInput(ctx context.Context, caller channel.Caller, tabID string) (*browserCall, error, bool) {
	if tabID == "" || !svc.BrowserEnabled || svc.Browsers == nil || !tabcreation.ValidTabID(tabID) {
		return nil, nil, false
	}
	session := svc.registeredBrowserSession(caller.UserID, tabID)
	if session == nil {
		return nil, nil, false
	}
	meta, callCtx, release, ok := svc.browserTabs.beginFastInputUse(ctx, caller.UserID, tabID)
	if !ok {
		return nil, nil, false
	}
	if meta.profiled && !svc.isBrowserProfileOwner(caller) {
		release()
		return nil, nil, false
	}
	if meta.routed && !caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) {
		release()
		return nil, browserRefusal(codes.PermissionDenied, "driving a browser tab routed through another Worker's network needs the tunnel:open permission"), true
	}
	return &browserCall{
		ctx:     callCtx,
		release: release,
		owner:   caller.UserID,
		actor:   browserActor(caller),
		tabID:   tabID,
		session: session,
	}, nil, true
}

func (svc *Service) handleSendBrowserInput(ctx context.Context, caller channel.Caller, req *leapmuxv1.SendBrowserInputRequest, sender channel.ResponseWriter) {
	if !requireBrowserUser(caller, sender) {
		return
	}
	var (
		call *browserCall
		ok   bool
	)
	if fastCall, fastErr, hit := svc.resolveFastBrowserInput(ctx, caller, req.GetTabId()); hit {
		if fastErr != nil {
			sendBrowserError(sender, fastErr)
			return
		}
		call, ok = fastCall, true
	} else {
		call, ok = svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
	}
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
// (SCOPE_BROWSER_WRITE with a direct account caller); the activation takes
// control from the agents for the pick when they control.
func (svc *Service) handleSetBrowserPicker(ctx context.Context, caller channel.Caller, req *leapmuxv1.SetBrowserPickerRequest, sender channel.ResponseWriter) {
	if !requireBrowserUser(caller, sender) {
		return
	}
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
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

// ---- OpenBrowserCdpEndpoint ---------------------------------------------------

// handleOpenBrowserCdpEndpoint returns a URL of the tab's raw CDP endpoint.
// It opens the session first and issues a URL only under agent control.
func (svc *Service) handleOpenBrowserCdpEndpoint(ctx context.Context, caller channel.Caller, req *leapmuxv1.OpenBrowserCdpEndpointRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
	if !ok {
		return
	}
	defer call.release()
	ctx = call.ctx
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	if err := call.session.EnsureOpen(ctx); err != nil {
		call.sendError(sender, err)
		return
	}
	unlock, err := svc.lockBrowserMutationErr(call)
	if err != nil {
		call.sendError(sender, err)
		return
	}
	resp, err := call.session.OpenCDPEndpoint(ctx, call.actor)
	unlock()
	if err != nil {
		call.sendError(sender, err)
		return
	}
	resp.Target = targetInfo(call.session, "")
	call.respond(sender, resp)
}

// ---- CheckBrowserClose, CaptureBrowserReport, CaptureBrowserViewportMatrix --

func (svc *Service) handleCheckBrowserClose(ctx context.Context, caller channel.Caller, req *leapmuxv1.CheckBrowserCloseRequest, sender channel.ResponseWriter) {
	if err := svc.checkBrowserTabsClose(ctx, caller, req.GetTabIds()); err != nil {
		sendBrowserError(sender, err)
		return
	}
	sendProtoResponse(sender, &leapmuxv1.CheckBrowserCloseResponse{})
}

func captureBrowserDiagnosticReport(
	ctx context.Context,
	session browserInspector,
	pageID string,
	actor browser.Actor,
	q *leapmuxv1.BrowserDiagnosticReportQuery,
) (artifact.BrowserMarkdownReport, *leapmuxv1.BrowserTargetInfo, error) {
	data, err := session.CollectDiagnosticData(ctx, pageID, actor, q)
	if err != nil {
		return artifact.BrowserMarkdownReport{}, nil, err
	}
	report, err := artifact.BuildBrowserDiagnosticReport(artifact.BrowserDiagnosticInput{
		PageTitle:  data.Target.GetTitle(),
		PageURL:    data.PageURL,
		Viewport:   data.Viewport,
		Screenshot: data.Screenshot,
		Console:    data.Console,
		Network:    data.Network,
		Activity:   data.Activity,
	})
	if err != nil {
		return artifact.BrowserMarkdownReport{}, nil, err
	}
	return report, data.Target, nil
}

func captureBrowserViewportMatrixReport(
	ctx context.Context,
	session browserInspector,
	pageID string,
	actor browser.Actor,
	q *leapmuxv1.BrowserViewportMatrixQuery,
) (artifact.BrowserMarkdownReport, *leapmuxv1.BrowserTargetInfo, error) {
	data, err := session.CaptureViewportMatrixImages(ctx, pageID, actor, q)
	if err != nil {
		return artifact.BrowserMarkdownReport{}, nil, err
	}
	shots := make([]artifact.BrowserViewportShot, len(data.Shots))
	for i, sh := range data.Shots {
		shots[i] = artifact.BrowserViewportShot{
			Viewport: sh.Viewport,
			Shot:     sh.Shot,
			PageURL:  sh.PageURL,
		}
	}
	report, err := artifact.BuildBrowserViewportMatrixReport(artifact.BrowserViewportMatrixInput{
		PageTitle: data.Target.GetTitle(),
		PageURL:   data.PageURL,
		Shots:     shots,
	})
	if err != nil {
		return artifact.BrowserMarkdownReport{}, nil, err
	}
	return report, data.Target, nil
}

func (svc *Service) handleCaptureBrowserReport(ctx context.Context, caller channel.Caller, req *leapmuxv1.CaptureBrowserReportRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	report, target, err := captureBrowserDiagnosticReport(call.ctx, call.session, req.GetTarget().GetPageId(), call.actor, req.GetQuery())
	if err != nil {
		call.sendError(sender, err)
		return
	}
	sanitizedURL := stripNUL(browser.SanitizeProvenanceURL(target.GetUrl()))
	pageTitle := stripNUL(target.GetTitle())
	var vw, vh int32
	if vp := call.session.State().GetViewport(); vp != nil {
		vw, vh = vp.GetWidth(), vp.GetHeight()
	}
	call.respond(sender, &leapmuxv1.CaptureBrowserReportResponse{
		ReportMarkdown: report.Markdown,
		DefaultTitle:   defaultBrowserArtifactTitle(pageTitle, sanitizedURL, "Browser diagnostic report"),
		DefaultSummary: report.Summary,
		Target:         target,
		ViewportWidth:  vw,
		ViewportHeight: vh,
	})
}

func (svc *Service) handleCaptureBrowserViewportMatrix(ctx context.Context, caller channel.Caller, req *leapmuxv1.CaptureBrowserViewportMatrixRequest, sender channel.ResponseWriter) {
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTarget().GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_WRITE}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	report, target, err := captureBrowserViewportMatrixReport(call.ctx, call.session, req.GetTarget().GetPageId(), call.actor, req.GetQuery())
	if err != nil {
		call.sendError(sender, err)
		return
	}
	sanitizedURL := stripNUL(browser.SanitizeProvenanceURL(target.GetUrl()))
	pageTitle := stripNUL(target.GetTitle())
	var vw, vh int32
	if vp := call.session.State().GetViewport(); vp != nil {
		vw, vh = vp.GetWidth(), vp.GetHeight()
	}
	call.respond(sender, &leapmuxv1.CaptureBrowserViewportMatrixResponse{
		ReportMarkdown: report.Markdown,
		DefaultTitle:   defaultBrowserArtifactTitle(pageTitle, sanitizedURL, "Responsive views"),
		DefaultSummary: report.Summary,
		Target:         target,
		ViewportWidth:  vw,
		ViewportHeight: vh,
	})
}

// ---- ListBrowserTabs ----------------------------------------------------------

func (svc *Service) handleListBrowserTabs(ctx context.Context, caller channel.Caller, req *leapmuxv1.ListBrowserTabsRequest, sender channel.ResponseWriter) {
	if req.TabId != nil {
		call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{
			tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ,
		}, sender)
		if ok {
			defer call.release()
			summary := browserTabSummary(call.stored, call.session)
			summary.ProfileName = call.profileName
			call.respond(sender, &leapmuxv1.ListBrowserTabsResponse{Tabs: []*leapmuxv1.BrowserTabSummary{
				summary,
			}})
		}
		return
	}
	if svc.refuseBrowsersDisabled(sender) {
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
	var profiles map[string]string
	for _, row := range rows {
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			slog.Warn("browser: skip an unreadable tab row", "tab_id", row.TabID, "error", err)
			continue
		}
		stored := browserRow{row: row, payload: payload.GetBrowser()}
		if stored.payload.GetProfileId() != "" && !svc.isBrowserProfileOwner(caller) && svc.browserProfileAccess(caller, stored) == nil {
			continue
		}
		session := svc.registeredBrowserSession(caller.UserID, row.TabID)
		summary := browserTabSummary(stored, session)
		if summary.GetProfileId() != "" {
			if profiles == nil {
				ownerProfiles, err := svc.Queries.ListBrowserProfiles(ctx, owner)
				if err != nil {
					sendBrowserError(sender, err)
					return
				}
				profiles = make(map[string]string, len(ownerProfiles))
				for _, row := range ownerProfiles {
					profiles[row.BrowserProfile.ID] = row.BrowserProfile.Name
				}
			}
			summary.ProfileName = profiles[summary.GetProfileId()]
		}
		resp.Tabs = append(resp.Tabs, summary)
	}
	sendProtoResponse(sender, resp)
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
		ProfileId:    p.GetProfileId(),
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

// ---- WatchBrowser ---------------------------------------------------------------

// browserWatch is the controller of one WatchBrowser stream. OnClientFrame runs on the
// receive loop of all streams of the channel, so it only stores the update. The goroutine
// of the stream applies it.
type browserWatch struct {
	cancel  context.CancelFunc
	updates *unreadUpdate[leapmuxv1.WatchBrowserRequest]
	sending atomic.Pointer[browserSentFrames]
}

func (w *browserWatch) OnClientFrame(payload []byte) {
	var req leapmuxv1.WatchBrowserRequest
	if err := proto.Unmarshal(payload, &req); err != nil {
		slog.Warn("WatchBrowser: dropping an undecodable frame", "error", err)
		return
	}
	if sent := w.sending.Load(); req.GetFeedback() != nil && (sent == nil || !sent.contains(req.GetFeedback().GetLastDecodedSeq())) {
		// Only a frame that the stream sent can be acknowledged.
		req.Feedback.LastDecodedSeq = 0
	}
	w.updates.put(&req)
}

// mergeBrowserUpdate returns the update that replaces unread. A viewer states its view and
// its configuration only when they change, so newest takes over the ones of unread that it
// does not state.
func mergeBrowserUpdate(unread, newest *leapmuxv1.WatchBrowserRequest) *leapmuxv1.WatchBrowserRequest {
	if unread == nil {
		return newest
	}
	if newest.GetView() == nil {
		newest.View = unread.GetView()
	}
	if newest.GetConfig() == nil {
		newest.Config = unread.GetConfig()
	}
	newest.Feedback = mergeMediaFeedback(unread.GetFeedback(), newest.GetFeedback())
	return newest
}

// The viewer gives the stream at most 8 adaptive frames awaiting an acknowledgement.
const maxTrackedSentFrames = 8

type browserSentFrames struct {
	seqs  [maxTrackedSentFrames]uint64
	count int
}

func (s *browserSentFrames) contains(seq uint64) bool {
	for i := range s.count {
		if s.seqs[i] == seq {
			return true
		}
	}
	return false
}

func (w *browserWatch) rememberSentFrame(seq uint64) {
	if seq == 0 {
		return
	}
	var next browserSentFrames
	next.seqs[0] = seq
	next.count = 1
	if prev := w.sending.Load(); prev != nil {
		copyCount := min(prev.count, maxTrackedSentFrames-1)
		copy(next.seqs[1:], prev.seqs[:copyCount])
		next.count += copyCount
	}
	w.sending.Store(&next)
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
	call, ok := svc.resolveBrowserCall(ctx, caller, browserCallRequest{tabID: req.GetTabId(), scope: leapmuxv1.Scope_SCOPE_BROWSER_READ}, sender)
	if !ok {
		return
	}
	defer call.release()
	release := svc.Browsers.Hold(call.tabID)
	defer release()
	streamCtx, cancel := context.WithCancel(call.ctx)
	defer cancel()
	sender = watchSender{ResponseWriter: sender, ctx: streamCtx}
	w := &browserWatch{cancel: cancel, updates: newUnreadUpdate(mergeBrowserUpdate)}
	unbind, bound := sender.BindStream(w)
	if !bound {
		sendFailedPrecondition(sender, msgStreamUnavailable)
		return
	}
	defer unbind()
	viewer := call.session.Watch(viewSizeOf(req.GetView()))
	defer viewer.Close()
	viewer.ApplyUpdate(req.GetConfig(), req.GetFeedback())
	changes, unsubscribe := call.session.Subscribe()
	defer unsubscribe()
	picks, unsubscribePicks := call.session.SubscribePicks()
	defer unsubscribePicks()
	if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_State{State: call.state()}}) {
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
			_ = sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{End: true})
			return
		case <-changes:
			if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_State{State: call.state()}}) {
				return
			}
		case pick := <-picks:
			if !sendBrowserEvent(sender, &leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_Pick{Pick: pick}}) {
				return
			}
		case <-w.updates.ready:
			update := w.updates.take()
			if update == nil {
				continue
			}
			if update.GetView() != nil {
				viewer.Resize(viewSizeOf(update.GetView()))
			}
			feedback := update.GetFeedback()
			if seq := feedback.GetLastDecodedSeq(); seq > lastAck {
				lastAck = seq
				if discardedSeq != 0 && seq >= sentBeforeDiscard {
					feedback.LastDecodedSeq = max(seq, discardedSeq)
					discardedSeq = 0
				}
			}
			viewer.ApplyUpdate(update.GetConfig(), feedback)
		case frame, open := <-frames:
			if !open {
				// The session closed: its tab is gone.
				_ = sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{End: true})
				return
			}
			frameSeq := browser.FrameSeq(frame)
			raw, err := proto.Marshal(&leapmuxv1.BrowserEvent{Event: &leapmuxv1.BrowserEvent_Frame{Frame: frame}})
			if err != nil {
				discard(frameSeq)
				continue
			}
			if budget := sender.MaxPayloadBudget(); budget != 0 && len(raw) > budget {
				// A frame that the channel cannot carry is dropped and
				// acknowledged, so the next frame can follow.
				slog.Debug("WatchBrowser: dropping a frame larger than the channel's budget", "bytes", len(raw), "budget", budget)
				discard(frameSeq)
				if video := frame.GetPacket().GetVideo(); video != nil && !video.GetKeyframe() {
					// The later pictures refer to this one, so the viewer can continue only
					// from a new keyframe. A dropped keyframe requests none, because the next
					// one would be as large.
					viewer.ApplyUpdate(nil, &leapmuxv1.MediaFeedback{RequestKeyframe: true})
				}
				continue
			}
			// Record the sequence before handing the frame to the transport.
			// An acknowledgement can arrive before SendStream returns.
			lastSent = frameSeq
			w.rememberSentFrame(lastSent)
			if sender.SendStream(streamCtx, &leapmuxv1.InnerStreamMessage{Payload: raw}) != nil {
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
		_ = sender.SendStream(context.Background(), channelwire.NewStreamDomainError(
			int32(codes.Internal),
			"could not encode a browser event",
			leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		))
		return false
	}
	return sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{Payload: raw}) == nil
}
