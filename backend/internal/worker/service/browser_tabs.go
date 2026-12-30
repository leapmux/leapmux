package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/coder/quartz"

	"google.golang.org/grpc/codes"

	"github.com/leapmux/leapmux/generated/contracts"
	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/internal/authscope"
	"github.com/leapmux/leapmux/internal/tabcreation"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"google.golang.org/protobuf/proto"
)

// browserManager is the part of the Worker's browser manager that the
// service calls. An interface, so the service tests need no real browser.
type browserManager interface {
	// Session returns a tab's session, and registers it on first use.
	Session(ctx context.Context, key browser.SessionKey) (browserSession, error)
	// Registered returns a tab's session when one is registered; it
	// registers nothing.
	Registered(tabID string) (browserSession, bool)
	LifecycleSessions() ([]browserSession, error)
	CloseSession(userID userid.UserID, tabID string)
	SuspendSession(tabID string)
	Hold(tabID string) (release func())
	Availability(context.Context) browser.Availability
	// BrowserPIDs returns the PIDs of the running or stopping browser.
	BrowserPIDs() []int
	WaitReady(ctx context.Context) error
	RemoveProfile(ctx context.Context, profileID string) error
	WaitProfileInactive(ctx context.Context, profileID string) error
	Shutdown(budget time.Duration)
}

// browserLifecycle covers a session's identity, state subscription, startup,
// screencast attachment, and controller ownership.
type browserLifecycle interface {
	TabID() string
	UserID() userid.UserID
	URL() string
	TabPage() (browser.TabPageMetadata, bool)
	State() *leapmuxv1.BrowserState
	Subscribe() (<-chan struct{}, func())
	EnsureOpen(ctx context.Context) error
	Watch(view browser.ViewSize) browserViewer
	Controller() leapmuxv1.BrowserController
	SetController(controller leapmuxv1.BrowserController)
	ProfileAccess(workerID, agentID string) context.Context
	GrantProfileAccess(generation, workerID, agentID string) error
	SetProfileBinding(agentID string)
}

// browserInspector covers read-only and capture queries against a session's
// pages, logs, picks, and wait conditions.
type browserInspector interface {
	Wait(ctx context.Context, req *leapmuxv1.WaitForBrowserRequest) (*leapmuxv1.WaitForBrowserResponse, error)
	TextInputAt(ctx context.Context, pageID string, at *leapmuxv1.BrowserPoint) (bool, *leapmuxv1.BrowserTargetInfo, error)
	Snapshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserSnapshotQuery) (*leapmuxv1.BrowserSnapshotResult, *leapmuxv1.BrowserTargetInfo, error)
	Find(ctx context.Context, pageID string, q *leapmuxv1.BrowserFindQuery) (*leapmuxv1.BrowserFindResult, *leapmuxv1.BrowserTargetInfo, error)
	Screenshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery, actor browser.Actor) (*leapmuxv1.BrowserScreenshotResult, *leapmuxv1.BrowserTargetInfo, error)
	CollectDiagnosticData(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserDiagnosticReportQuery) (*browser.DiagnosticData, error)
	CaptureViewportMatrixImages(ctx context.Context, pageID string, actor browser.Actor, q *leapmuxv1.BrowserViewportMatrixQuery) (*browser.ViewportMatrixData, error)
	Console(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserConsoleQuery) (*leapmuxv1.BrowserConsoleResult, *leapmuxv1.BrowserTargetInfo, error)
	NetworkList(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserNetworkListQuery) (*leapmuxv1.BrowserNetworkListResult, *leapmuxv1.BrowserTargetInfo, error)
	NetworkGet(ctx context.Context, pageID string, q *leapmuxv1.BrowserNetworkGetQuery) (*leapmuxv1.BrowserNetworkGetResult, *leapmuxv1.BrowserTargetInfo, error)
	Read(ctx context.Context, pageID string, q *leapmuxv1.BrowserReadQuery, actor browser.Actor) (*leapmuxv1.BrowserReadResult, *leapmuxv1.BrowserTargetInfo, error)
	Picks(caller string, q *leapmuxv1.BrowserPicksQuery) (*leapmuxv1.BrowserPicksResult, error)
	PickByID(pickID string) (*leapmuxv1.BrowserPick, error)
	SubscribePicks() (<-chan *leapmuxv1.BrowserPick, func())
	Activity(q *leapmuxv1.BrowserActivityQuery) (*leapmuxv1.BrowserActivityResult, error)
}

// browserSessionActor covers page mutations, user input, picker toggles,
// refusal logging, and CDP access.
type browserSessionActor interface {
	ApplyInput(ctx context.Context, viewerID string, seq uint64, events []*leapmuxv1.BrowserInputEvent) error
	Act(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error)
	SetPicker(ctx context.Context, active bool, activationID string) error
	LogRefusal(actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, err error)
	OpenCDPEndpoint(ctx context.Context, actor browser.Actor) (*leapmuxv1.OpenBrowserCdpEndpointResponse, error)
}

// browserEvidence covers session recordings, downloads, and file chooser
// uploads.
type browserEvidence interface {
	Recordings(ctx context.Context) (*leapmuxv1.BrowserRecordingsResult, error)
	ReadRecording(ctx context.Context, req *leapmuxv1.ReadBrowserRecordingRequest) (*leapmuxv1.ReadBrowserRecordingResponse, error)
	ReadRecordingFrame(ctx context.Context, recordingID string, frameIndex uint32) (*leapmuxv1.BrowserRecordedFrame, error)
	Downloads() *leapmuxv1.BrowserDownloadsResult
	ReadDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error)
	ReadDownloadAll(downloadID string, maxBytes int) ([]byte, *leapmuxv1.BrowserDownload, error)
	ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest, resolve browser.ProvidedFilesResolver) error
}

// browserSession is the part of a session that the handlers call.
// *browser.Session satisfies it through sessionAdapter, which only turns its
// viewer into a browserViewer.
type browserSession interface {
	LifecycleSnapshot() (browser.LifecycleSnapshot, error)
	browserLifecycle
	browserInspector
	browserSessionActor
	browserEvidence
}

// browserViewer is one watcher of a session's screencast.
type browserViewer interface {
	Frames() <-chan *leapmuxv1.BrowserFrame
	Ack(seq uint64)
	Resize(view browser.ViewSize)
	Close()
}

// managerAdapter makes *browser.Manager a browserManager: the manager returns
// *browser.Session, and Go does not let that satisfy a method that returns
// the interface.
type managerAdapter struct{ m *browser.Manager }

func (a managerAdapter) Session(ctx context.Context, key browser.SessionKey) (browserSession, error) {
	s, err := a.m.Session(ctx, key)
	if err != nil {
		return nil, err
	}
	return sessionAdapter{s}, nil
}

func (a managerAdapter) Registered(tabID string) (browserSession, bool) {
	s, ok := a.m.Registered(tabID)
	if !ok {
		return nil, false
	}
	return sessionAdapter{s}, true
}

func (a managerAdapter) CloseSession(userID userid.UserID, tabID string) {
	a.m.CloseSession(userID, tabID)
}
func (a managerAdapter) SuspendSession(tabID string) { a.m.SuspendSession(tabID) }
func (a managerAdapter) Hold(tabID string) func()    { return a.m.Hold(tabID) }
func (a managerAdapter) Availability(ctx context.Context) browser.Availability {
	return a.m.Availability(ctx)
}
func (a managerAdapter) BrowserPIDs() []int                  { return a.m.BrowserPIDs() }
func (a managerAdapter) WaitReady(ctx context.Context) error { return a.m.WaitReady(ctx) }
func (a managerAdapter) RemoveProfile(ctx context.Context, profileID string) error {
	return a.m.RemoveProfile(ctx, profileID)
}
func (a managerAdapter) WaitProfileInactive(ctx context.Context, profileID string) error {
	return a.m.WaitProfileInactive(ctx, profileID)
}
func (a managerAdapter) Shutdown(budget time.Duration) { a.m.Shutdown(budget) }

// sessionAdapter makes *browser.Session a browserSession.
type sessionAdapter struct{ *browser.Session }

func (s sessionAdapter) Watch(view browser.ViewSize) browserViewer { return s.Session.Watch(view) }

// SetBrowserManager installs the Worker's browser manager. Passing nil clears
// the manager so nil checks do not see a typed nil adapter.
func (svc *Service) SetBrowserManager(m *browser.Manager) {
	if m == nil {
		svc.Browsers = nil
		return
	}
	svc.Browsers = managerAdapter{m}
}

func browserSessionOwnedBy(session browserSession, owner userid.UserID) bool {
	return session != nil && session.UserID().MatchesUser(owner)
}

func (svc *Service) registeredBrowserSession(owner userid.UserID, tabID string) browserSession {
	if svc.Browsers == nil {
		return nil
	}
	session, found := svc.Browsers.Registered(tabID)
	if !found || !browserSessionOwnedBy(session, owner) {
		return nil
	}
	return session
}

func (svc *Service) ownsBrowserResources(ctx context.Context, owner userid.UserID, tabID string) bool {
	ownerID, ok := userid.OwnerFilter(owner)
	if !ok {
		return false
	}
	if svc.registeredBrowserSession(owner, tabID) != nil {
		return true
	}
	row, err := svc.Queries.GetTabCreation(ctx, db.GetTabCreationParams{
		UserID: ownerID, WorkerID: svc.WorkerID, TabID: tabID,
	})
	return err == nil && leapmuxv1.TabType(row.TabType) == leapmuxv1.TabType_TAB_TYPE_BROWSER
}

// browserTabClosed releases what a closed BROWSER tab held. The caller
// holds the tab's lock. The close cancels its pending URL rewrite and ends
// its session, browser context, and recordings. CloseSession takes the
// recordings out of the quota. The close also removes its directories
// under <DataDir>/browser/, whether or not a session was
// registered. applyTabCloseEffects calls it after the close committed, for
// every path that closes a tab.
func (svc *Service) browserTabClosed(userID userid.UserID, tabID string) {
	if svc.Browsers != nil {
		if session, found := svc.Browsers.Registered(tabID); found && !browserSessionOwnedBy(session, userID) {
			return
		}
	}
	svc.browserTabs.cancelUses(userID, tabID, errBrowserClosed, nil)
	svc.browserTabs.cancelRewrite(tabID)
	svc.browserTabs.waitMutations(tabID)
	if svc.Browsers != nil {
		svc.Browsers.CloseSession(userID, tabID)
	}
	for _, kind := range browser.TabDirKinds {
		dir, err := browser.TabDir(svc.DataDir, kind, tabID)
		if err != nil {
			slog.Warn("browser: keep the directories of a tab whose id no path may take", "tab_id", tabID, "error", err)
			return
		}
		if err := os.RemoveAll(dir); err != nil {
			slog.Warn("browser: remove a closed tab's directory", "dir", dir, "error", err)
		}
	}
}

// requireBrowserUser protects controller transitions, human input, and
// pick routing from tab callers. The registrar checks browser:write.
func requireBrowserUser(caller channel.Caller, sender channel.ResponseWriter) bool {
	if !caller.IsDirectAccount() {
		sendPermissionDenied(sender, "this browser command requires a direct account caller")
		return false
	}
	return true
}

func browserRefusal(code codes.Code, format string, args ...any) error {
	return browserRefusalWithReason(code, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED, format, args...)
}

func browserRefusalWithReason(code codes.Code, reason leapmuxv1.RpcErrorReason, format string, args ...any) error {
	return &rpcStatusError{
		code:    code,
		message: fmt.Sprintf(format, args...),
		domain:  leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		reason:  reason,
	}
}

// sendBrowserError answers err with its status code, browser domain, and any
// structured reason. It handles service-level *rpcStatusError refusals, typed
// *browser.*Error session errors, context cancellation/deadlines, and internal
// failures through one path.
func sendBrowserError(sender channel.ResponseWriter, err error) {
	if status, ok := errors.AsType[*rpcStatusError](err); ok {
		domain := status.domain
		if domain == leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_UNSPECIFIED {
			domain = leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER
		}
		_ = sender.SendErrorWithDetails(int32(status.code), status.message, domain, status.reason)
		return
	}
	_ = sender.SendErrorWithDetails(
		int32(browserErrorCode(err)),
		err.Error(),
		leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_UNSPECIFIED,
	)
}

// authorizeBrowserPayloadGrants checks the scope grants and request invariants
// of a BROWSER payload that hold on both RPC entry and crash recovery (where
// the caller has no live transport session and the stored request already holds
// its stamped owner_tab_id).
func (svc *Service) authorizeBrowserPayloadGrants(caller channel.Caller, payload *leapmuxv1.TabPayload) error {
	browserPayload := payload.GetBrowser()
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE) {
		return browserRefusal(codes.PermissionDenied, "opening a browser tab needs the browser:write permission")
	}
	if profileID := browserPayload.GetProfileId(); profileID != "" {
		if !tabcreation.ValidTabID(profileID) {
			return browserRefusal(codes.InvalidArgument, "profile_id must be a valid profile ID")
		}
		if browserPayload.GetOffline() {
			return browserRefusal(codes.InvalidArgument, "offline browser tabs cannot use a persistent profile")
		}
	}
	if network := browserPayload.GetNetworkWorkerId(); network != "" {
		if browserPayload.GetOffline() {
			return browserRefusal(codes.InvalidArgument, "offline browser tabs cannot use network_worker_id")
		}
		if !caller.Allows(leapmuxv1.Scope_SCOPE_TUNNEL_OPEN) {
			return browserRefusal(codes.PermissionDenied, "routing a browser tab through another Worker's network needs the tunnel:open permission")
		}
		if network == svc.WorkerID {
			return browserRefusal(codes.InvalidArgument, "network_worker_id identifies this Worker; leave it empty to use this Worker's network")
		}
	}
	if doc := browserPayload.GetInitialDocument(); doc != nil {
		if !browserPayload.GetOffline() {
			return browserRefusal(codes.InvalidArgument, "initial_document requires offline browser mode")
		}
		if browserPayload.GetUrl() != "" {
			return browserRefusal(codes.InvalidArgument, "url must be empty when initial_document is set")
		}
		if _, err := validateOfflineBrowserDocument(doc); err != nil {
			return err
		}
		if doc.GetAddress() != nil && !caller.Allows(leapmuxv1.Scope_SCOPE_ARTIFACT_READ) {
			return browserRefusal(codes.PermissionDenied, "opening an artifact in an offline browser tab needs the artifact:read permission")
		}
	}
	return nil
}

// authorizeBrowserPayload checks the grant and the unstamped request.
// Mutable admission rules run only for a new creation, after the coordinator
// checks for a saved result for the same request.
func (svc *Service) authorizeBrowserPayload(caller channel.Caller, payload *leapmuxv1.TabPayload) error {
	browserPayload := payload.GetBrowser()
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE) {
		return browserRefusal(codes.PermissionDenied, "opening a browser tab needs the browser:write permission")
	}
	if browserPayload.GetProfileId() != "" && !svc.isBrowserProfileOwner(caller) {
		return browserRefusal(codes.PermissionDenied, "opening a persistent browser profile requires a live direct account caller")
	}
	if browserPayload.GetBoundAgentId() != "" && !caller.IsDirectAccount() {
		return browserRefusal(codes.PermissionDenied, "binding an agent requires a direct account caller")
	}
	if !caller.IsDirectAccount() && caller.SourceTabID == "" {
		return browserRefusal(codes.FailedPrecondition, "open a browser tab from an agent or terminal tab, or as the user")
	}
	if browserPayload.GetTitle() != "" {
		return browserRefusal(codes.InvalidArgument, "title must be empty when opening a browser tab")
	}
	if browserPayload.GetRevision() != 0 {
		return browserRefusal(codes.InvalidArgument, "the Worker sets the browser tab revision")
	}
	if browserPayload.GetOwnerTabId() != "" {
		return browserRefusal(codes.InvalidArgument, "owner_tab_id must be empty: the Worker sets the owner")
	}
	if err := svc.authorizeBrowserPayloadGrants(caller, payload); err != nil {
		return err
	}
	if browserPayload.GetInitialDocument() != nil {
		if !isDirectArtifactCaller(caller) {
			return browserRefusal(codes.PermissionDenied, "opening an offline artifact document requires a direct account caller")
		}
		if svc.DataDir == "" {
			return browserRefusal(codes.Unavailable, "this Worker has no data directory to stage offline documents")
		}
	} else if rawURL := browserPayload.GetUrl(); rawURL != "" {
		if err := browser.URLAllowed(rawURL); err != nil {
			return browserRefusal(codes.InvalidArgument, "%s", err.Error())
		}
	}
	return nil
}

// validateOfflineBrowserDocument validates an offline initial_document source
// and returns the normalized media type for an inline document, or "" for an
// address-backed document whose media type comes from the stored snapshot.
func validateOfflineBrowserDocument(doc *leapmuxv1.BrowserArtifactDocument) (string, error) {
	switch src := doc.GetSource().(type) {
	case *leapmuxv1.BrowserArtifactDocument_Address:
		if src.Address == nil {
			return "", browserRefusal(codes.InvalidArgument, "initial_document address must not be empty")
		}
		return "", nil
	case *leapmuxv1.BrowserArtifactDocument_Inline:
		content := src.Inline.GetContent()
		if len(content) == 0 {
			return "", browserRefusal(codes.InvalidArgument, "initial_document inline content must not be empty")
		}
		if len(content) > contracts.MaxArtifactSourceBytes {
			return "", browserRefusal(codes.InvalidArgument, "initial_document inline content exceeds the maximum artifact source size")
		}
		mediaType, ok := normalizeOfflineDocumentMediaType(src.Inline.GetMediaType())
		if !ok {
			return "", browserRefusal(codes.InvalidArgument, "initial_document media_type must be text/html or image/svg+xml")
		}
		return mediaType, nil
	default:
		return "", browserRefusal(codes.InvalidArgument, "initial_document must specify either address or inline")
	}
}

func normalizeOfflineDocumentMediaType(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "text/html", "text/html; charset=utf-8", "text/html;charset=utf-8":
		return "text/html; charset=utf-8", true
	case "image/svg+xml":
		return "image/svg+xml", true
	default:
		return "", false
	}
}

// checkBrowserBinding runs inside the binding write transaction. An existing
// failover prevents new associations before it starts enumerating browsers.
// A tab without a local agent row can belong to another Worker.
func (svc *Service) checkBrowserBinding(ctx context.Context, q *db.Queries, userID userid.UserID, field, agentID string) error {
	if agentID == "" {
		return nil
	}
	if !tabcreation.ValidTabID(agentID) {
		return browserRefusal(codes.InvalidArgument, "%s is not a tab id", field)
	}
	owner, ok := userid.OwnerFilter(userID)
	if !ok {
		return errCreationOwnerMissing
	}
	if svc.HubAuthorityID != "" {
		_, err := q.FindActiveAgentFailoverForAttempt(ctx, db.FindActiveAgentFailoverForAttemptParams{
			OwnerUserID: owner, WorkerID: svc.WorkerID, HubAuthorityID: svc.HubAuthorityID, AgentID: agentID,
		})
		if err == nil {
			return browserRefusal(codes.FailedPrecondition, "%s identifies an agent with a pending failover", field)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}
	row, err := q.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.ClosedAt.Valid || row.ReplacedByAgentID != "" {
		return browserRefusal(codes.InvalidArgument, "%s identifies a closed agent tab of this Worker", field)
	}
	creation, err := q.GetTabCreation(ctx, db.GetTabCreationParams{UserID: owner, WorkerID: svc.WorkerID, TabID: agentID})
	if err == nil && creation.TabType == int64(leapmuxv1.TabType_TAB_TYPE_AGENT) && creation.TeardownPending {
		return browserRefusal(codes.FailedPrecondition, "%s identifies an agent tab that is closing", field)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

// withBrowserOwner returns a copy of the request whose BROWSER payload states
// the caller as its owner: the caller's SourceTabID for an agent, and nothing
// for the user. The owner is therefore always the tab that made the call, and
// a retried request from the same tab hashes the same.
func withBrowserOwner(caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest) *leapmuxv1.RegisterTabPayloadRequest {
	stamped := proto.CloneOf(r)
	owner := ""
	if !caller.IsDirectAccount() {
		owner = caller.SourceTabID
	}
	stamped.GetPayload().GetBrowser().OwnerTabId = owner
	return stamped
}

// checkBrowserClose enforces the Browser close rules for one tab. Agents may
// close an agent-controlled tab. Retirement stops the tab recording.
func (svc *Service) checkBrowserClose(ctx context.Context, caller channel.Caller, tabID string) error {
	_, _, err := svc.readAndCheckBrowserClose(ctx, caller, tabID)
	return err
}

func (svc *Service) readAndCheckBrowserClose(ctx context.Context, caller channel.Caller, tabID string) (db.WorkerTabPayload, bool, error) {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return db.WorkerTabPayload{}, false, nil
	}
	row, err := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.WorkerTabPayload{}, false, nil
	}
	if err != nil {
		return db.WorkerTabPayload{}, false, err
	}
	if err := svc.checkBrowserCloseRow(caller, row); err != nil {
		return row, true, err
	}
	return row, true, nil
}

// checkBrowserCloseRow validates browser close authorization against an already
// fetched worker_tab_payloads row. Scope is checked before WorkspaceArchived so
// callers without browser:write cannot probe archive state.
func (svc *Service) checkBrowserCloseRow(caller channel.Caller, row db.WorkerTabPayload) error {
	if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_BROWSER {
		return nil
	}
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE) {
		return browserRefusal(codes.PermissionDenied, "%s", authscope.NotGrantedDenial(leapmuxv1.Scope_SCOPE_BROWSER_WRITE))
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return err
	}
	if p := payload.GetBrowser(); p.GetProfileId() != "" && !svc.isBrowserProfileOwner(caller) &&
		svc.browserProfileAccess(caller, browserRow{row: row, payload: p}) == nil {
		return errBrowserProfileAccess
	}
	if row.WorkspaceArchived {
		return errBrowserArchived
	}
	if !caller.IsDirectAccount() {
		session := svc.registeredBrowserSession(caller.UserID, row.TabID)
		if session != nil {
			if session.Controller() == leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER {
				return browserRefusal(codes.FailedPrecondition, "the user controls this browser tab")
			}
		} else {
			payload, err := decodeTabPayload(row.Payload)
			if err != nil {
				return err
			}
			if payload.GetBrowser().GetOwnerTabId() == "" {
				return browserRefusal(codes.FailedPrecondition, "the user controls this browser tab")
			}
		}
	}
	return nil
}

// checkBrowserTabsClose applies the browser's close rules to each requested
// tab ID before the caller submits a Hub tombstone, refusing the whole batch
// at the first refusal. It reads each tab's stored kind in batched queries so
// non-browser payload tabs are ignored and browser tabs are always checked.
func (svc *Service) checkBrowserTabsClose(ctx context.Context, caller channel.Caller, rawTabIDs []string) error {
	owner, ok := userid.OwnerFilter(caller.UserID)
	if !ok {
		return nil
	}
	seen := make(map[string]struct{}, len(rawTabIDs))
	tabIDs := make([]string, 0, len(rawTabIDs))
	for _, id := range rawTabIDs {
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		tabIDs = append(tabIDs, id)
	}
	if len(tabIDs) == 0 {
		return nil
	}
	const chunkSize = 500
	rowsByID := make(map[string]db.WorkerTabPayload, len(tabIDs))
	for start := 0; start < len(tabIDs); start += chunkSize {
		end := min(start+chunkSize, len(tabIDs))
		rows, err := svc.Queries.ListWorkerTabPayloadsByUserAndTabIDs(ctx, db.ListWorkerTabPayloadsByUserAndTabIDsParams{
			UserID: owner,
			TabIds: tabIDs[start:end],
		})
		if err != nil {
			return err
		}
		for _, row := range rows {
			rowsByID[row.TabID] = row
		}
	}
	for _, id := range tabIDs {
		row, found := rowsByID[id]
		if !found {
			continue
		}
		if err := svc.checkBrowserCloseRow(caller, row); err != nil {
			return err
		}
	}
	return nil
}

// browserPageRewriteDebounce groups quick changes to the page URL and title
// into one write.
const browserPageRewriteDebounce = 2 * time.Second

// browserTabState is the service's own state of the BROWSER tabs: a lock per
// tab, pending updates to the page metadata, and the metadata that each row
// was last read or written with.
//
// The tab's lock serializes the steps that read or write a tab's row against
// each other and against the close: resolving a call's row and registering
// its session, archive, binding, page metadata, evidence writes, and close.
// A call for a tab whose row is gone fails with NotFound, so no session
// registers after a close.
type browserTabState struct {
	mu        sync.Mutex
	locks     map[string]*browserTabLock
	uses      map[string]map[*browserUse]struct{}
	closing   map[string]int
	mutations map[string]*browserTabMutations
	inputMeta map[string]browserInputMeta
	stopping  bool
	rewrites  map[string]*browserPageRewrite // nil after shutdown stops scheduling
	written   map[string]browserWrittenPage
}

type browserWrittenPage struct {
	page    browser.TabPageMetadata
	offline bool
}

type browserTabLock struct {
	mu   sync.Mutex
	refs int
}

type browserTabMutations struct {
	active  int
	waiters int
	done    chan struct{}
}

// browserInputMeta caches the immutable routing metadata of a committed,
// unarchived Browser tab so handleSendBrowserInput can skip SQLite reads and
// protobuf decoding on every input batch. Any close, archive, or cancellation
// invalidates the entry under browserTabState.mu.
type browserInputMeta struct {
	owner    userid.UserID
	routed   bool
	profiled bool
}

// browserPageRewrite is a pending rewrite of one tab's page metadata.
type browserPageRewrite struct {
	timer *quartz.Timer
}

func newBrowserTabState() *browserTabState {
	return &browserTabState{
		locks:     map[string]*browserTabLock{},
		uses:      map[string]map[*browserUse]struct{}{},
		closing:   map[string]int{},
		mutations: map[string]*browserTabMutations{},
		inputMeta: map[string]browserInputMeta{},
		rewrites:  map[string]*browserPageRewrite{},
		written:   map[string]browserWrittenPage{},
	}
}

func (b *browserTabState) beginClosing(tabID string) func() {
	b.mu.Lock()
	b.closing[tabID]++
	delete(b.inputMeta, tabID)
	b.mu.Unlock()
	return sync.OnceFunc(func() {
		b.mu.Lock()
		if b.closing[tabID] <= 1 {
			delete(b.closing, tabID)
		} else {
			b.closing[tabID]--
		}
		b.mu.Unlock()
	})
}

func (b *browserTabState) isClosing(tabID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closing[tabID] > 0
}

func (b *browserTabState) beginMutation(tabID string) func() {
	b.mu.Lock()
	m := b.mutations[tabID]
	if m == nil {
		m = &browserTabMutations{done: make(chan struct{})}
		b.mutations[tabID] = m
	}
	m.active++
	b.mu.Unlock()
	return sync.OnceFunc(func() {
		b.mu.Lock()
		m.active--
		if m.active == 0 {
			if b.mutations[tabID] == m {
				delete(b.mutations, tabID)
			}
			close(m.done)
		}
		b.mu.Unlock()
	})
}

func (b *browserTabState) waitMutations(tabID string) {
	for {
		b.mu.Lock()
		m := b.mutations[tabID]
		if m == nil || m.active == 0 {
			b.mu.Unlock()
			return
		}
		m.waiters++
		done := m.done
		b.mu.Unlock()
		<-done
		b.mu.Lock()
		m.waiters--
		b.mu.Unlock()
	}
}

func (b *browserTabState) rememberInputMeta(tabID string, meta browserInputMeta) {
	b.mu.Lock()
	if !b.stopping && b.closing[tabID] == 0 {
		b.inputMeta[tabID] = meta
	}
	b.mu.Unlock()
}

func (b *browserTabState) invalidateInputMeta(tabID string) {
	b.mu.Lock()
	delete(b.inputMeta, tabID)
	b.mu.Unlock()
}

// lock takes a tab's lock and returns its release.
func (b *browserTabState) lock(tabID string) (unlock func()) {
	b.mu.Lock()
	l := b.locks[tabID]
	if l == nil {
		l = &browserTabLock{}
		b.locks[tabID] = l
	}
	l.refs++
	b.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		b.mu.Lock()
		l.refs--
		if l.refs == 0 {
			delete(b.locks, tabID)
		}
		b.mu.Unlock()
	}
}

// cancelRewrite drops a tab's pending rewrite and what the service knows of
// its row.
func (b *browserTabState) cancelRewrite(tabID string) {
	b.mu.Lock()
	rewrite := b.rewrites[tabID]
	delete(b.rewrites, tabID)
	delete(b.written, tabID)
	b.mu.Unlock()
	if rewrite != nil && rewrite.timer != nil {
		rewrite.timer.Stop()
	}
}

// knownPage is the page metadata and offline mode last read from or written to
// the tab's row.
func (b *browserTabState) knownPage(tabID string) (browserWrittenPage, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	page, ok := b.written[tabID]
	return page, ok
}

func (b *browserTabState) rememberPage(tabID string, page browser.TabPageMetadata, offline bool) {
	b.mu.Lock()
	b.written[tabID] = browserWrittenPage{page: page, offline: offline}
	b.mu.Unlock()
}

func keepSuspendedPageTitle(page browser.TabPageMetadata, active bool, stored browser.TabPageMetadata) browser.TabPageMetadata {
	if !active && page.URL == stored.URL {
		page.Title = stored.Title
	}
	return page
}

// BrowserSessionChanged schedules a rewrite when the page metadata differs
// from the tab's row. The row holds only URLs the browser may open.
func (svc *Service) BrowserSessionChanged(tabID string) {
	if svc.Browsers == nil {
		return
	}
	session, ok := svc.Browsers.Registered(tabID)
	if !ok {
		return
	}
	page, active := session.TabPage()
	b := svc.browserTabs
	b.mu.Lock()
	written, known := b.written[tabID]
	_, pending := b.rewrites[tabID]
	if b.rewrites == nil || !known || written.page == keepSuspendedPageTitle(page, active, written.page) || pending || browser.URLAllowedForMode(page.URL, written.offline) != nil {
		b.mu.Unlock()
		return
	}
	rewrite := &browserPageRewrite{}
	b.rewrites[tabID] = rewrite
	b.mu.Unlock()
	// The timer is made outside the lock: a clock may block in AfterFunc, as
	// a test's trap does.
	timer := svc.Clock.AfterFunc(browserPageRewriteDebounce, func() { svc.flushBrowserPageRewrite(tabID, rewrite) }, "browser", "page-rewrite")
	b.mu.Lock()
	if b.rewrites[tabID] == rewrite {
		rewrite.timer = timer
		b.mu.Unlock()
		return
	}
	b.mu.Unlock()
	timer.Stop()
}

// flushBrowserPageRewrite claims the rewrite while holding the tab's lock.
// A close or shutdown may have canceled the timer while it waited for the lock.
func (svc *Service) flushBrowserPageRewrite(tabID string, rewrite *browserPageRewrite) {
	b := svc.browserTabs
	unlock := b.lock(tabID)
	b.mu.Lock()
	if b.rewrites[tabID] != rewrite {
		b.mu.Unlock()
		unlock()
		return
	}
	delete(b.rewrites, tabID)
	b.mu.Unlock()
	session, ok := svc.Browsers.Registered(tabID)
	wrote := ok && svc.rewriteBrowserPageLocked(bgCtx(), session)
	unlock()
	if wrote {
		// A page can return to the previously stored URL before the write
		// finishes. Its callback then sees the old value and skips scheduling.
		svc.BrowserSessionChanged(tabID)
	}
}

// stopBrowserPageRewrites cancels the timers and saves each live session's
// current page metadata. It takes each tab's lock, so a rewrite that has started
// finishes before shutdown proceeds. The returned sessions remain readable
// after the manager drops its registrations during shutdown.
func (svc *Service) stopBrowserPageRewrites() []browserSession {
	b := svc.browserTabs
	b.mu.Lock()
	pending := b.rewrites
	tabIDs := make([]string, 0, len(b.written))
	for tabID := range b.written {
		tabIDs = append(tabIDs, tabID)
	}
	b.rewrites = nil
	b.mu.Unlock()
	for _, rewrite := range pending {
		if rewrite.timer != nil {
			rewrite.timer.Stop()
		}
	}
	if svc.Browsers == nil {
		return nil
	}
	sessions := make([]browserSession, 0, len(tabIDs))
	for _, tabID := range tabIDs {
		unlock := b.lock(tabID)
		if session, ok := svc.Browsers.Registered(tabID); ok {
			svc.rewriteBrowserPageLocked(bgCtx(), session)
			sessions = append(sessions, session)
		}
		unlock()
	}
	return sessions
}

// rewriteBrowserPageLocked writes the session's URL and title. The caller
// holds the tab's lock.
func (svc *Service) rewriteBrowserPageLocked(ctx context.Context, session browserSession) bool {
	tabID := session.TabID()
	written, known := svc.browserTabs.knownPage(tabID)
	page, active := session.TabPage()
	page = keepSuspendedPageTitle(page, active, written.page)
	if !known || page == written.page || browser.URLAllowedForMode(page.URL, written.offline) != nil {
		return false
	}
	offline := written.offline
	updated, err := svc.updateBrowserPayloadLocked(ctx, session.UserID(), tabID, func(_ *db.Queries, p *leapmuxv1.BrowserTabPayload) (bool, error) {
		offline = p.GetOffline()
		if browser.URLAllowedForMode(page.URL, offline) != nil {
			return false, nil
		}
		if p.GetUrl() == page.URL && p.GetTitle() == page.Title {
			return false, nil
		}
		p.Url = page.URL
		p.Title = page.Title
		return true, nil
	})
	if err != nil {
		if !errors.Is(err, errBrowserTabGone) && !errors.Is(err, errBrowserArchived) {
			slog.Warn("browser: save a tab's page metadata", "tab_id", tabID, "error", err)
		}
		return false
	}
	if !updated {
		return false
	}
	svc.browserTabs.rememberPage(tabID, page, offline)
	return true
}

// errBrowserTabGone is the outcome of a payload update for a tab whose row
// is gone.
var errBrowserTabGone = errors.New("the browser tab is closed")

// updateBrowserPayloadLocked reads a BROWSER tab's row, applies change, and
// writes the row with UpdateWorkerTabPayload, which never inserts; it then
// publishes TabPayloadRegistered when the update changes one row. The caller
// holds the tab's lock. A change that reports false writes nothing and returns
// (false, nil). An archived tab is refused with errBrowserArchived.
func (svc *Service) updateBrowserPayloadLocked(
	ctx context.Context,
	userID userid.UserID,
	tabID string,
	change func(*db.Queries, *leapmuxv1.BrowserTabPayload) (bool, error),
) (bool, error) {
	var updated *leapmuxv1.TabPayload
	if err := svc.inTransaction(ctx, func(tx *sql.Tx) error {
		payload, err := mutateBrowserPayloadInTx(ctx, svc.Queries.WithTx(tx), userID, tabID, false, change)
		if err != nil {
			return err
		}
		updated = payload
		return nil
	}); err != nil {
		return false, err
	}
	if updated == nil {
		return false, nil
	}
	svc.TabPayloads.publishRegistered(userID, tabID, updated)
	return true, nil
}

// mutateBrowserPayloadInTx loads a browser tab's payload inside an open
// transaction, applies change, increments its revision, and persists the
// updated row. It returns (nil, nil) when change reports no modification.
func mutateBrowserPayloadInTx(
	ctx context.Context,
	q *db.Queries,
	userID userid.UserID,
	tabID string,
	allowArchived bool,
	change func(*db.Queries, *leapmuxv1.BrowserTabPayload) (bool, error),
) (*leapmuxv1.TabPayload, error) {
	owner, ownerOK := userid.OwnerFilter(userID)
	if !ownerOK {
		return nil, errBrowserTabGone
	}
	row, err := q.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errBrowserTabGone
	}
	if err != nil {
		return nil, err
	}
	if !allowArchived && row.WorkspaceArchived {
		return nil, errBrowserArchived
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return nil, err
	}
	browserPayload := payload.GetBrowser()
	if browserPayload == nil {
		return nil, fmt.Errorf("tab %s is not a browser tab", tabID)
	}
	changed, err := change(q, browserPayload)
	if err != nil || !changed {
		return nil, err
	}
	if browserPayload.Revision == math.MaxUint64 {
		return nil, errors.New("the browser tab revision has reached its limit")
	}
	browserPayload.Revision++
	blob, err := proto.Marshal(payload)
	if err != nil {
		return nil, err
	}
	rows, err := q.UpdateWorkerTabPayload(ctx, db.UpdateWorkerTabPayloadParams{Payload: blob, UserID: owner, TabID: tabID})
	if err != nil {
		return nil, err
	}
	if rows == 0 {
		return nil, errBrowserTabGone
	}
	return payload, nil
}

func (a managerAdapter) LifecycleSessions() ([]browserSession, error) {
	sessions, err := a.m.LifecycleSessions()
	if err != nil {
		return nil, err
	}
	out := make([]browserSession, len(sessions))
	for i, s := range sessions {
		out[i] = sessionAdapter{s}
	}
	return out, nil
}
