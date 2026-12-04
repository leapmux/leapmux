package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/coder/quartz"

	"google.golang.org/grpc/codes"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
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
	CloseSession(userID userid.UserID, tabID string)
	SuspendSession(tabID string)
	Hold(tabID string) (release func())
	Availability() browser.Availability
	// BrowserPIDs returns the PID of each running browser process: the shared
	// browser's and each profile's. It is empty when none runs.
	BrowserPIDs() []int
	// ListProfiles lists the Worker's named profiles; DeleteProfile removes
	// one, unless inUse or the manager finds it in use.
	ListProfiles() ([]string, error)
	DeleteProfile(name string, inUse func() (bool, error)) error
	// CloseCDPEndpoints closes the raw CDP endpoint of every session and
	// disconnects its clients, which read reason.
	CloseCDPEndpoints(reason string)
	Shutdown(budget time.Duration)
}

// browserSession is the part of a session that the handlers call.
// *browser.Session satisfies it through sessionAdapter, which only turns its
// viewer into a browserViewer.
type browserSession interface {
	TabID() string
	UserID() userid.UserID
	URL() string
	State() *leapmuxv1.BrowserState
	Subscribe() (<-chan struct{}, func())
	EnsureOpen(ctx context.Context) error
	Watch(view browser.ViewSize) browserViewer
	ApplyInput(ctx context.Context, viewerID string, seq uint64, events []*leapmuxv1.BrowserInputEvent) error
	Controller() leapmuxv1.BrowserController
	SetController(controller leapmuxv1.BrowserController)
	SetBoundAgent(agentID string)
	Act(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest) (*leapmuxv1.ActOnBrowserResponse, error)
	Wait(ctx context.Context, req *leapmuxv1.WaitForBrowserRequest) (*leapmuxv1.WaitForBrowserResponse, error)
	Snapshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserSnapshotQuery) (*leapmuxv1.BrowserSnapshotResult, error)
	Find(ctx context.Context, pageID string, q *leapmuxv1.BrowserFindQuery) (*leapmuxv1.BrowserFindResult, error)
	Screenshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserScreenshotQuery) (*leapmuxv1.BrowserScreenshotResult, error)
	Console(pageID, caller string, q *leapmuxv1.BrowserConsoleQuery) (*leapmuxv1.BrowserConsoleResult, error)
	NetworkList(pageID, caller string, q *leapmuxv1.BrowserNetworkListQuery) (*leapmuxv1.BrowserNetworkListResult, error)
	NetworkGet(ctx context.Context, pageID, caller string, q *leapmuxv1.BrowserNetworkGetQuery) (*leapmuxv1.BrowserNetworkGetResult, error)
	Read(ctx context.Context, actor browser.Actor, pageID string, q *leapmuxv1.BrowserReadQuery) (*leapmuxv1.BrowserReadResult, error)
	SetPicker(ctx context.Context, active bool) error
	Picks(caller string, q *leapmuxv1.BrowserPicksQuery) (*leapmuxv1.BrowserPicksResult, error)
	SubscribePicks() (<-chan *leapmuxv1.BrowserPick, func())
	// Activity reads the activity log; LogRefusal records an agent's action
	// that the service refused before the session ran it.
	Activity(q *leapmuxv1.BrowserActivityQuery) (*leapmuxv1.BrowserActivityResult, error)
	LogRefusal(actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, err error)
	// Recordings lists the tab's recordings, and ReadRecording reads one of
	// them; UserIsRecording reports a recording that the user started.
	Recordings(ctx context.Context) (*leapmuxv1.BrowserRecordingsResult, error)
	ReadRecording(ctx context.Context, req *leapmuxv1.ReadBrowserRecordingRequest) (*leapmuxv1.ReadBrowserRecordingResponse, error)
	UserIsRecording() bool
	// Downloads lists the tab's downloads, and ReadDownload reads one;
	// ProvideFiles answers the file chooser of the active page.
	Downloads() *leapmuxv1.BrowserDownloadsResult
	ReadDownload(req *leapmuxv1.ReadBrowserDownloadRequest) (*leapmuxv1.ReadBrowserDownloadResponse, error)
	ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest) error
	// AnswerApproval answers an approval that an agent's action waits for.
	AnswerApproval(approvalID string, decision leapmuxv1.BrowserApprovalDecision) error
	// AdmitAgent applies the agent policy ASK to an agent's call; summary is
	// the call's CLI command, which the OPEN approval shows.
	AdmitAgent(ctx context.Context, actor browser.Actor, summary string, approvalTimeoutMs int32) error
	// SetRawCDP allows or forbids raw CDP for the tab; OpenCDPEndpoint
	// returns a URL of the tab's raw CDP endpoint.
	SetRawCDP(allowed bool)
	OpenCDPEndpoint(actor browser.Actor) (*leapmuxv1.OpenBrowserCdpEndpointResponse, error)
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
func (a managerAdapter) SuspendSession(tabID string)        { a.m.SuspendSession(tabID) }
func (a managerAdapter) Hold(tabID string) func()           { return a.m.Hold(tabID) }
func (a managerAdapter) Availability() browser.Availability { return a.m.Availability() }
func (a managerAdapter) BrowserPIDs() []int                 { return a.m.BrowserPIDs() }
func (a managerAdapter) ListProfiles() ([]string, error)    { return a.m.ListProfiles() }
func (a managerAdapter) CloseCDPEndpoints(reason string)    { a.m.CloseCDPEndpoints(reason) }
func (a managerAdapter) Shutdown(budget time.Duration)      { a.m.Shutdown(budget) }
func (a managerAdapter) DeleteProfile(name string, inUse func() (bool, error)) error {
	return a.m.DeleteProfile(name, inUse)
}

// sessionAdapter makes *browser.Session a browserSession.
type sessionAdapter struct{ *browser.Session }

func (s sessionAdapter) Watch(view browser.ViewSize) browserViewer { return s.Session.Watch(view) }

// SetBrowserManager installs the Worker's browser manager.
func (svc *Service) SetBrowserManager(m *browser.Manager) {
	svc.Browsers = managerAdapter{m}
}

// browserTabClosed releases what a closed BROWSER tab held, under the tab's
// lock: its pending URL rewrite, its session and browser context, its
// recordings (CloseSession stops them and takes them out of the quota), and
// its directories under <DataDir>/browser/, whether or not a session was
// registered. applyTabCloseEffects calls it after the close committed, for
// every path that closes a tab.
func (svc *Service) browserTabClosed(userID userid.UserID, tabID string) {
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	svc.browserTabs.cancelRewrite(tabID)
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

// callerIsBrowserUser reports whether the caller is the user to every browser
// rule: its grant allows SCOPE_BROWSER_CONTROL, which lies outside the
// delegation ceiling, so no process in a tab or a quake terminal holds it.
// Every other caller is an agent, which its SourceTabID identifies.
func callerIsBrowserUser(caller channel.Caller) bool {
	return caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_CONTROL)
}

// agentIsBrowserTab reports whether an agent caller is the tab tabID. The
// comparison is never between two empty values: an empty SourceTabID matches
// no tab, and an empty owner or binding matches no agent.
func agentIsBrowserTab(caller channel.Caller, tabID string) bool {
	return caller.SourceTabID != "" && caller.SourceTabID == tabID
}

// errForeignBrowserTab is the refusal of an agent's use of a BROWSER tab
// that it neither owns nor is bound to.
const errForeignBrowserTab = "this browser tab belongs to another agent"

// errUserRecordingBrowserTab is the refusal of an agent's close of its own
// BROWSER tab while a recording that the user started runs in it.
const errUserRecordingBrowserTab = "the user is recording this browser tab"

// browserStatus is the refusal of a browser rule, with the status code that
// answers it.
type browserStatus struct {
	code    codes.Code
	message string
}

func (e *browserStatus) Error() string { return e.message }

func browserRefusal(code codes.Code, format string, args ...any) error {
	return &browserStatus{code: code, message: fmt.Sprintf(format, args...)}
}

// sendBrowserError answers err with its status code, or Internal for an
// error that is not a refusal.
func sendBrowserError(sender channel.ResponseWriter, err error) {
	var status *browserStatus
	if errors.As(err, &status) {
		_ = sender.SendError(int32(status.code), status.message)
		return
	}
	sendInternalError(sender, err.Error())
}

// authorizeBrowserPayload checks a BROWSER payload against its caller at the
// RPC entry of RegisterTabPayload, which itself requires only
// SCOPE_FILE_READ. It refuses, in this order:
//   - a caller whose grant lacks SCOPE_BROWSER_WRITE: opening a page is a write
//   - a profile in an agent's payload: a profile holds the user's persistent
//     sign-ins, so only the user opens a tab with one, and may then bind an
//     agent to it
//   - an agent with no SourceTabID: it can own no tab
//   - an agent under the agent policy OFF
//   - a payload that states an owner: the Worker sets the owner, never a client
//   - a network Worker that is this Worker: the field must be empty then
//   - a profile that another tab's payload names: a profile backs one tab at
//     a time. This check refuses early; the insert of the row checks again
//     under a lock (persistPayloadCreation), so two registrations at once
//     cannot both pass.
//   - a binding that is no tab id, or that names a closed agent tab of this
//     Worker (see checkBrowserBinding)
//
// It accepts any other network Worker: the Hub refuses the route's channel to
// a Worker that the user does not own.
func (svc *Service) authorizeBrowserPayload(ctx context.Context, caller channel.Caller, tabID string, payload *leapmuxv1.TabPayload) error {
	browserPayload := payload.GetBrowser()
	if !caller.Allows(leapmuxv1.Scope_SCOPE_BROWSER_WRITE) {
		return browserRefusal(codes.PermissionDenied, "opening a browser tab needs the browser:write permission")
	}
	// Before every other rule of an agent: a profile is the user's, whatever
	// else the caller lacks.
	if browserPayload.GetProfile() != "" && !callerIsBrowserUser(caller) {
		return browserRefusal(codes.PermissionDenied, "only the user can open a browser profile")
	}
	if !callerIsBrowserUser(caller) && caller.SourceTabID == "" {
		return browserRefusal(codes.FailedPrecondition, "open a browser tab from an agent or terminal tab, or as the user")
	}
	if svc.agentBrowsersOff(browserActor(caller)) {
		return browserRefusal(codes.FailedPrecondition, browser.MsgAgentBrowsersOff)
	}
	if browserPayload.GetOwnerTabId() != "" {
		return browserRefusal(codes.InvalidArgument, "owner_tab_id must be empty: the Worker sets the owner")
	}
	if network := browserPayload.GetNetworkWorkerId(); network != "" && network == svc.WorkerID {
		return browserRefusal(codes.InvalidArgument, "network_worker_id names this Worker; leave it empty to use this Worker's network")
	}
	if profile := browserPayload.GetProfile(); profile != "" {
		inUse, err := svc.browserProfileInUse(ctx, profile, caller.UserID.String(), tabID)
		if err != nil {
			return err
		}
		if inUse {
			return profileInUseRefusal(profile)
		}
	}
	if bound := browserPayload.GetBoundAgentId(); bound != "" {
		return svc.checkBrowserBinding(ctx, "bound_agent_id", bound)
	}
	return nil
}

// profileInUseRefusal refuses the registration of a tab whose profile another
// tab's payload names.
func profileInUseRefusal(profile string) error {
	return browserRefusal(codes.FailedPrecondition, "the profile %s is in use by another browser tab", profile)
}

// browserProfileInUse reports whether a BROWSER tab's stored payload names
// profile, of any user: a profile's directory belongs to the Worker. The row
// of exceptTab of exceptUser does not count, so a retried registration of one
// tab is not its own rival. A payload that does not decode is logged and
// skipped.
func (svc *Service) browserProfileInUse(ctx context.Context, profile, exceptUser, exceptTab string) (bool, error) {
	return browserProfileInUseIn(ctx, svc.Queries, profile, exceptUser, exceptTab)
}

// browserProfileInUseIn is browserProfileInUse on the rows that q reads, such
// as a transaction's.
func browserProfileInUseIn(ctx context.Context, q *db.Queries, profile, exceptUser, exceptTab string) (bool, error) {
	rows, err := q.ListAllWorkerTabPayloads(ctx)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_BROWSER || row.UserID == exceptUser && row.TabID == exceptTab {
			continue
		}
		payload, err := decodeTabPayload(row.Payload)
		if err != nil {
			slog.Warn("browser: skip an unreadable tab row", "tab_id", row.TabID, "error", err)
			continue
		}
		if payload.GetBrowser().GetProfile() == profile {
			return true, nil
		}
	}
	return false, nil
}

// checkBrowserBinding checks the agent that a binding names, a non-empty id
// that field carries. The agent may run on another Worker of the user: a
// Worker cannot read another Worker's tabs, so it accepts every well-formed
// tab id that names no agent tab of its own. The binding grants access only to
// a call whose SourceTabID equals the id, which the tab socket sets and the
// relaying Worker states, so no client can forge it. An agent tab of this
// Worker must be open.
func (svc *Service) checkBrowserBinding(ctx context.Context, field, agentID string) error {
	if !tabcreation.ValidTabID(agentID) {
		return browserRefusal(codes.InvalidArgument, "%s is not a tab id", field)
	}
	row, err := svc.Queries.GetAgentByID(ctx, agentID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if row.ClosedAt.Valid {
		return browserRefusal(codes.InvalidArgument, "%s names a closed agent tab of this Worker", field)
	}
	return nil
}

// withBrowserOwner returns a copy of the request whose BROWSER payload states
// the caller as its owner: the caller's SourceTabID for an agent, and nothing
// for the user. The owner is therefore always the tab that made the call, and
// a retried request from the same tab hashes the same.
func withBrowserOwner(caller channel.Caller, r *leapmuxv1.RegisterTabPayloadRequest) *leapmuxv1.RegisterTabPayloadRequest {
	stamped := proto.CloneOf(r)
	owner := ""
	if !callerIsBrowserUser(caller) {
		owner = caller.SourceTabID
	}
	stamped.GetPayload().GetBrowser().OwnerTabId = owner
	return stamped
}

// refuseForeignBrowserClose refuses an agent's close of a stored BROWSER tab
// that it does not own, and reports whether it refused. A user's close, a
// close of a tab of another kind, and a close of a tab whose row is absent
// (the close stays idempotent) pass.
func (svc *Service) refuseForeignBrowserClose(ctx context.Context, caller channel.Caller, sender channel.ResponseWriter, tabID string) bool {
	if err := svc.checkBrowserClose(ctx, caller, tabID); err != nil {
		sendBrowserError(sender, err)
		return true
	}
	return false
}

// checkBrowserClose is refuseForeignBrowserClose's rule, for the close
// inspections, which refuse a whole batch. An agent may close only a BROWSER
// tab that it owns, and not while a recording that the user started runs in
// it.
func (svc *Service) checkBrowserClose(ctx context.Context, caller channel.Caller, tabID string) error {
	if callerIsBrowserUser(caller) {
		return nil
	}
	payload, err := svc.TabPayloads.Get(ctx, caller.UserID.String(), tabID)
	if errors.Is(err, ErrTabPayloadNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	browserPayload := payload.GetBrowser()
	if browserPayload == nil {
		return nil
	}
	if !agentIsBrowserTab(caller, browserPayload.GetOwnerTabId()) {
		return browserRefusal(codes.FailedPrecondition, errForeignBrowserTab)
	}
	if svc.Browsers != nil {
		if session, registered := svc.Browsers.Registered(tabID); registered && session.UserIsRecording() {
			return browserRefusal(codes.FailedPrecondition, errUserRecordingBrowserTab)
		}
	}
	return nil
}

// validBrowserURL is the payload's URL rule: empty (the tab opens
// about:blank) or a URL that browser.URLAllowed accepts.
func validBrowserURL(raw string) error {
	if raw == "" {
		return nil
	}
	return browser.URLAllowed(raw)
}

// refuseForeignBrowserCreationCancel refuses an agent's cancel of a pending
// BROWSER creation that another tab, or the user, started. It reads the owner
// from the stored request, which the RPC entry stamped.
func refuseForeignBrowserCreationCancel(caller channel.Caller, row db.TabCreation) error {
	if leapmuxv1.TabType(row.TabType) != leapmuxv1.TabType_TAB_TYPE_BROWSER || callerIsBrowserUser(caller) {
		return nil
	}
	var request leapmuxv1.RegisterTabPayloadRequest
	if err := proto.Unmarshal(row.RequestPayload, &request); err != nil {
		return fmt.Errorf("decode the pending browser creation: %w", err)
	}
	if !agentIsBrowserTab(caller, request.GetPayload().GetBrowser().GetOwnerTabId()) {
		return browserRefusal(codes.FailedPrecondition, errForeignBrowserTab)
	}
	return nil
}

// checkTabsClose applies the browser's close rules to each payload-backed
// tab of a close that the CLI inspects before it submits the Hub tombstone,
// and refuses the whole close at the first refusal. It reads each tab's
// stored kind, because the requested kind comes from the client.
func (svc *Service) checkTabsClose(ctx context.Context, caller channel.Caller, tabs []*leapmuxv1.TabIdent) error {
	for _, tab := range tabs {
		switch tab.GetTabType() {
		case leapmuxv1.TabType_TAB_TYPE_FILE, leapmuxv1.TabType_TAB_TYPE_IMAGE, leapmuxv1.TabType_TAB_TYPE_BROWSER:
			if err := svc.checkBrowserClose(ctx, caller, tab.GetTabId()); err != nil {
				return err
			}
		case leapmuxv1.TabType_TAB_TYPE_AGENT, leapmuxv1.TabType_TAB_TYPE_TERMINAL, leapmuxv1.TabType_TAB_TYPE_UNSPECIFIED:
		}
	}
	return nil
}

// browserURLRewriteDebounce delays the rewrite of a tab's stored URL, so a
// page that navigates in quick steps writes its row once.
const browserURLRewriteDebounce = 2 * time.Second

// browserTabState is the service's own state of the BROWSER tabs: a lock per
// tab, the pending rewrites of their stored URLs, and the URL that each row
// was last read or written with.
//
// The tab's lock serializes the steps that read or write a tab's row against
// each other and against the close: resolving a call's row and registering
// its session, a binding, a URL rewrite, and the close. A call for a tab whose
// row is gone fails with NotFound, so no session registers after a close.
type browserTabState struct {
	mu       sync.Mutex
	locks    map[string]*browserTabLock
	rewrites map[string]*browserURLRewrite
	written  map[string]string
	// profileRegistration serializes the registrations of the tabs that name
	// a profile: each checks that no other row names its profile, and
	// inserts its own row, under it (persistPayloadCreation).
	profileRegistration sync.Mutex
}

type browserTabLock struct {
	mu   sync.Mutex
	refs int
}

// browserURLRewrite is a pending rewrite of one tab's stored URL.
type browserURLRewrite struct {
	userID userid.UserID
	timer  *quartz.Timer
}

func newBrowserTabState() *browserTabState {
	return &browserTabState{
		locks:    map[string]*browserTabLock{},
		rewrites: map[string]*browserURLRewrite{},
		written:  map[string]string{},
	}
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

// knownURL is the URL that a tab's row was last read or written with.
func (b *browserTabState) knownURL(tabID string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	url, ok := b.written[tabID]
	return url, ok
}

// rememberURL records the URL that a tab's row holds.
func (b *browserTabState) rememberURL(tabID, url string) {
	b.mu.Lock()
	b.written[tabID] = url
	b.mu.Unlock()
}

// BrowserSessionChanged is the manager's OnSessionChange: when a session's
// URL differs from the one its row holds, it schedules a rewrite of the row
// after the debounce. A URL that the URL rule refuses stays out of the row.
func (svc *Service) BrowserSessionChanged(tabID string) {
	if svc.Browsers == nil {
		return
	}
	session, ok := svc.Browsers.Registered(tabID)
	if !ok {
		return
	}
	url := session.URL()
	b := svc.browserTabs
	b.mu.Lock()
	written, known := b.written[tabID]
	_, pending := b.rewrites[tabID]
	if !known || written == url || pending || browser.URLAllowed(url) != nil {
		b.mu.Unlock()
		return
	}
	rewrite := &browserURLRewrite{userID: session.UserID()}
	b.rewrites[tabID] = rewrite
	b.mu.Unlock()
	// The timer is made outside the lock: a clock may block in AfterFunc, as
	// a test's trap does.
	timer := svc.Clock.AfterFunc(browserURLRewriteDebounce, func() { svc.flushBrowserURLRewrite(tabID) }, "browser", "url-rewrite")
	b.mu.Lock()
	if b.rewrites[tabID] == rewrite {
		rewrite.timer = timer
	}
	b.mu.Unlock()
}

// flushBrowserURLRewrite runs a tab's pending rewrite now.
func (svc *Service) flushBrowserURLRewrite(tabID string) {
	b := svc.browserTabs
	b.mu.Lock()
	rewrite := b.rewrites[tabID]
	delete(b.rewrites, tabID)
	b.mu.Unlock()
	if rewrite == nil {
		return
	}
	if rewrite.timer != nil {
		rewrite.timer.Stop()
	}
	svc.rewriteBrowserURL(bgCtx(), rewrite.userID, tabID)
}

// flushBrowserURLRewrites runs every pending rewrite now: the shutdown calls
// it before the database closes, so no committed navigation is lost.
func (svc *Service) flushBrowserURLRewrites() {
	b := svc.browserTabs
	b.mu.Lock()
	tabIDs := make([]string, 0, len(b.rewrites))
	for tabID := range b.rewrites {
		tabIDs = append(tabIDs, tabID)
	}
	b.mu.Unlock()
	for _, tabID := range tabIDs {
		svc.flushBrowserURLRewrite(tabID)
	}
}

// rewriteBrowserURL writes a session's URL into its tab's row, under the tab's
// lock, and publishes the payload again when the update changed the row.
func (svc *Service) rewriteBrowserURL(ctx context.Context, userID userid.UserID, tabID string) {
	unlock := svc.browserTabs.lock(tabID)
	defer unlock()
	if svc.Browsers == nil {
		return
	}
	session, ok := svc.Browsers.Registered(tabID)
	if !ok {
		return
	}
	url := session.URL()
	if browser.URLAllowed(url) != nil {
		return
	}
	err := svc.updateBrowserPayloadLocked(ctx, userID, tabID, func(p *leapmuxv1.BrowserTabPayload) bool {
		if p.GetUrl() == url {
			return false
		}
		p.Url = url
		return true
	})
	if err != nil {
		slog.Warn("browser: rewrite a tab's stored URL", "tab_id", tabID, "error", err)
		return
	}
	svc.browserTabs.rememberURL(tabID, url)
}

// errBrowserTabGone is the outcome of a payload update for a tab whose row
// is gone.
var errBrowserTabGone = errors.New("the browser tab is closed")

// updateBrowserPayloadLocked reads a BROWSER tab's row, applies change, and
// writes the row with UpdateWorkerTabPayload, which never inserts; it then
// publishes TabPayloadRegistered when the update changed one row. The caller
// holds the tab's lock. A change that reports false writes nothing.
func (svc *Service) updateBrowserPayloadLocked(ctx context.Context, userID userid.UserID, tabID string, change func(*leapmuxv1.BrowserTabPayload) bool) error {
	owner, ownerOK := userid.OwnerFilter(userID)
	if !ownerOK {
		return errBrowserTabGone
	}
	row, err := svc.Queries.GetWorkerTabPayload(ctx, db.GetWorkerTabPayloadParams{UserID: owner, TabID: tabID})
	if errors.Is(err, sql.ErrNoRows) {
		return errBrowserTabGone
	}
	if err != nil {
		return err
	}
	payload, err := decodeTabPayload(row.Payload)
	if err != nil {
		return err
	}
	browserPayload := payload.GetBrowser()
	if browserPayload == nil {
		return fmt.Errorf("tab %s is not a browser tab", tabID)
	}
	if !change(browserPayload) {
		return nil
	}
	blob, err := proto.Marshal(payload)
	if err != nil {
		return err
	}
	rows, err := svc.Queries.UpdateWorkerTabPayload(ctx, db.UpdateWorkerTabPayloadParams{Payload: blob, UserID: owner, TabID: tabID})
	if err != nil {
		return err
	}
	if rows == 1 {
		svc.TabPayloads.publishRegistered(userID, tabID, payload)
	}
	return nil
}
