package service

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
)

type browserLifetimeManager struct {
	*fakeBrowserManager
	beforeRegister func()
	wrap           func(browserSession) browserSession
}

func (m browserLifetimeManager) Session(ctx context.Context, key browser.SessionKey) (browserSession, error) {
	if m.beforeRegister != nil {
		m.beforeRegister()
	}
	session, err := m.fakeBrowserManager.Session(ctx, key)
	if err != nil {
		return nil, err
	}
	if m.wrap != nil {
		return m.wrap(session), nil
	}
	return session, nil
}

type browserLifetimeSession struct {
	browserSession
	act          func(context.Context, browser.Actor, *leapmuxv1.ActOnBrowserRequest, browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error)
	provideFiles func(context.Context, *leapmuxv1.ProvideBrowserFilesRequest) error
}

func (s browserLifetimeSession) Act(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
	return s.act(ctx, actor, req, options)
}

func (s browserLifetimeSession) ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest) error {
	return s.provideFiles(ctx, req)
}

type pausingBrowserControls struct {
	browserSession
	beforeChange func()
}

func TestBrowserCancellationRequiresMatchingOwner(t *testing.T) {
	t.Parallel()
	const tabID = "browser-call-owner"
	state := newBrowserTabState()
	unlock := state.lock(tabID)
	defer unlock()

	owner := userid.MustNew("owner")
	foreignOwner := userid.MustNew("foreign-owner")
	ownerCall, releaseOwner := state.beginUse(t.Context(), owner, browser.Actor{}, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	defer releaseOwner()
	foreignCall, releaseForeign := state.beginUse(t.Context(), foreignOwner, browser.Actor{}, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	defer releaseForeign()
	unownedCall, releaseUnowned := state.beginUse(t.Context(), userid.UserID{}, browser.Actor{}, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE)
	defer releaseUnowned()

	state.cancelUses(userid.UserID{}, tabID, errBrowserArchived, nil)
	require.NoError(t, context.Cause(unownedCall))
	require.NoError(t, context.Cause(ownerCall))
	require.NoError(t, context.Cause(foreignCall))

	state.cancelUses(owner, tabID, errBrowserArchived, nil)
	require.ErrorIs(t, context.Cause(ownerCall), errBrowserArchived)
	require.NoError(t, context.Cause(foreignCall))
	require.NoError(t, context.Cause(unownedCall))
}

func (s pausingBrowserControls) SetController(controller leapmuxv1.BrowserController) {
	s.beforeChange()
	s.browserSession.SetController(controller)
}

func (s pausingBrowserControls) SetRawCDP(allowed bool) {
	s.beforeChange()
	s.browserSession.SetRawCDP(allowed)
}

func TestBrowserControlCommitsBeforeAnArchiveCanSupersedeIt(t *testing.T) {
	t.Parallel()
	const tabID = "b-control-commit"
	for _, tc := range []struct {
		name    string
		method  string
		request proto.Message
	}{
		{
			name: "controller", method: leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
			request: &leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT},
		},
		{
			name: "raw CDP", method: leapmuxv1connect.WorkerBrowserServiceSetBrowserRawCdpProcedure,
			request: &leapmuxv1.SetBrowserRawCdpRequest{TabId: tabID, Allowed: true},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, fake := setupBrowserService(t)
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			entering, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
				return pausingBrowserControls{browserSession: session, beforeChange: func() {
					close(entering)
					<-resume
				}}
			}}
			changed := make(chan *testResponseWriter, 1)
			go func() {
				changed <- callBrowser(t, d, browserUserCaller(), tc.method, tc.request)
			}()
			testutil.Receive(t, entering, "control write to reach its mutation")
			archived := make(chan struct{})
			var archiveErr error
			go func() {
				defer close(archived)
				_, archiveErr = svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
					[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
			}()
			eventuallyTrue(t, "archive reaches the tab lifetime lock or returns", func() bool {
				select {
				case <-archived:
					return true
				default:
					return browserTabLockUsers(svc, tabID) >= 2
				}
			})
			release()
			testutil.Receive(t, archived, "archive to finish")
			require.NoError(t, archiveErr)
			requireBrowserAllowed(t, testutil.Receive(t, changed, "control reply"), "the admitted control change committed")
			state := fake.session(tabID).State()
			assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, state.GetStatus())
		})
	}
}

func TestBrowserArchiveInvalidatesTheFirstWrite(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-first-write"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
		return browserLifetimeSession{browserSession: session, act: func(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
			close(entered)
			<-resume
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return session.Act(ctx, actor, req, options)
		}}
	}}
	done := make(chan *testResponseWriter, 1)
	const method = leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	go func() {
		done <- callBrowser(t, d, browserAgentCaller("agent-tab"), method, browserRequest(method, tabID))
	}()
	<-entered
	_, err := svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
		[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
	require.NoError(t, err)
	release()
	w := <-done
	requireBrowserCode(t, w, codes.FailedPrecondition, "archived workspace")
	assert.Empty(t, w.responsesSnapshot())
	assert.Empty(t, fake.session(tabID).actions())
}

func TestBrowserCloseCancelsPendingCreationAndStopsRecording(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-creating-recording"
	entered, resume, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer func() { release(); <-done }()
	svc.afterPayloadPersistenceFn = func(context.Context) {
		close(entered)
		<-resume
	}
	caller := browserAgentCaller("agent-tab")
	go func() {
		defer close(done)
		callBrowser(t, d, caller, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure,
			registerBrowserRequest(tabID, browserTabPayload("", "", "")))
	}()
	<-entered
	requireBrowserAllowed(t, startLifetimeTestRecording(t, d, tabID), "the user starts recording")
	session := fake.session(tabID)
	session.setUserRecording(true)

	closed := callBrowser(t, d, caller, leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
		closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	requireNoRejection(t, closed)
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.True(t, row.CancelAction.Valid)
	assert.False(t, session.UserIsRecording())
	assert.Nil(t, fake.session(tabID))
}

func TestBrowserUnbindingEndsAnOPENDelayedRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-delayed-read"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("", "", "agent-tab")}))
	session := openBrowserSession(t, d, fake, tabID)
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	session.mu.Lock()
	session.onAdmit = func() {
		close(entered)
		<-resume
	}
	session.mu.Unlock()
	done := make(chan *testResponseWriter, 1)
	go func() {
		done <- callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure,
			&leapmuxv1.ListBrowserTabsRequest{TabId: proto.String(tabID)})
	}()
	<-entered
	requireBrowserAllowed(t, callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID}), "the user removes the binding")
	release()

	w := <-done
	requireBrowserCode(t, w, codes.FailedPrecondition, errForeignBrowserTab)
	assert.Empty(t, w.responsesSnapshot())
}

func TestBrowserUnbindingEndsTheFormerAgentsWatch(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-watched-binding"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("", "", "agent-tab")}))
	w := newTestWriter()
	done := make(chan struct{})
	const method = leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure
	go func() {
		defer close(done)
		dispatchBrowserCaller(d, browserAgentCaller("agent-tab"), method, browserRequest(method, tabID), w)
	}()
	viewer := watchViewer(t, w, fake, tabID)
	defer func() { w.deliverStreamRequest(nil, true); <-done }()
	require.NotNil(t, streamEvent(t, w, 0).GetState())
	requireBrowserAllowed(t, callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID}), "the user removes the binding")
	viewer.frames <- &leapmuxv1.BrowserFrame{Seq: 1}
	fake.session(tabID).changed()
	fake.session(tabID).pick(&leapmuxv1.BrowserPick{PickId: "pick-after-unbind"})
	eventuallyTrue(t, "the next stream message", func() bool { return len(w.streamsSnapshot()) >= 2 })
	messages := w.streamsSnapshot()
	assert.True(t, messages[1].GetEnd())
	assert.Empty(t, messages[1].GetPayload())
}

func TestBrowserChooserStagingCannotOutliveClose(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	const tabID = "b-chooser-staging"
	registerStoredBrowserTab(t, svc, tabID, "")
	dir, err := browser.TabDir(svc.DataDir, browser.TabDirUploads, tabID)
	require.NoError(t, err)
	entered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
		return browserLifetimeSession{browserSession: session, provideFiles: func(context.Context, *leapmuxv1.ProvideBrowserFilesRequest) error {
			close(entered)
			<-resume
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "sample.txt"), []byte("sample"), 0o600)
		}}
	}}
	provided := make(chan *testResponseWriter, 1)
	go func() {
		provided <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure,
			&leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "chooser1", Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "sample.txt", Data: []byte("sample")}}})
	}()
	<-entered
	closed := make(chan *testResponseWriter, 1)
	go func() {
		closed <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	}()
	var closeResponse *testResponseWriter
	eventuallyTrue(t, "close reaches the tab lifetime lock or returns", func() bool {
		select {
		case closeResponse = <-closed:
			return true
		default:
		}
		return browserTabLockUsers(svc, tabID) >= 2
	})
	release()
	requireBrowserAllowed(t, <-provided, "files reach the chooser")
	if closeResponse == nil {
		closeResponse = <-closed
	}
	requireBrowserAllowed(t, closeResponse, "the tab closes")
	assert.NoDirExists(t, dir)
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure,
		&leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "chooser1"})
	requireBrowserCode(t, w, codes.NotFound, "")
	assert.NoDirExists(t, dir, "a later chooser submission leaves no files")
}

func TestBrowserArchiveWaitsForFirstSessionRegistration(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-register-archive"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	registering, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, beforeRegister: func() {
		close(registering)
		<-resume
	}}
	const method = leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	acted := make(chan *testResponseWriter, 1)
	go func() {
		acted <- callBrowser(t, d, browserAgentCaller("agent-tab"), method, browserRequest(method, tabID))
	}()
	<-registering

	archived := make(chan struct{})
	var archiveErr error
	go func() {
		defer close(archived)
		_, archiveErr = svc.ApplyTabArchiveState(t.Context(), leapmuxv1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, testTabOwner,
			[]*leapmuxv1.TabIdent{{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}})
	}()
	eventuallyTrue(t, "archive reaches the tab lifetime lock or returns", func() bool {
		select {
		case <-archived:
			return true
		default:
			return browserTabLockUsers(svc, tabID) >= 2
		}
	})
	release()
	<-archived
	<-acted
	require.NoError(t, archiveErr)
	assert.Equal(t, leapmuxv1.BrowserSessionStatus_BROWSER_SESSION_STATUS_SUSPENDED, fake.session(tabID).State().GetStatus())
}

func browserTabLockUsers(svc *Service, tabID string) int {
	svc.browserTabs.mu.Lock()
	defer svc.browserTabs.mu.Unlock()
	if lock := svc.browserTabs.locks[tabID]; lock != nil {
		return lock.refs
	}
	return 0
}

func TestBrowserPageListAsksForOPENWhileTheUserControls(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	const tabID = "b-user-open-approval"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("", "", "agent-tab")}))
	require.NoError(t, svc.browserPolicy.Set(leapmuxv1.WorkerBrowserAgentPolicy_WORKER_BROWSER_AGENT_POLICY_ASK))
	approvals := make(chan *leapmuxv1.BrowserApproval, 1)
	manager := browser.NewManager(browser.ManagerConfig{
		OnApproval: func(_ context.Context, _ string, approval *leapmuxv1.BrowserApproval) {
			approvals <- approval
		},
	})
	t.Cleanup(func() { manager.Shutdown(time.Second) })
	svc.SetBrowserManager(manager)
	done := make(chan *testResponseWriter, 1)
	go func() {
		done <- callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceListBrowserTabsProcedure,
			&leapmuxv1.ListBrowserTabsRequest{TabId: proto.String(tabID)})
	}()
	eventuallyTrue(t, "OPEN admission or an RPC response", func() bool { return len(approvals) != 0 || len(done) != 0 })
	require.Len(t, approvals, 1)
	approval := <-approvals
	assert.Equal(t, leapmuxv1.BrowserApprovalKind_BROWSER_APPROVAL_KIND_OPEN, approval.GetKind())
	requireBrowserAllowed(t, callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceAnswerBrowserApprovalProcedure,
		&leapmuxv1.AnswerBrowserApprovalRequest{TabId: tabID, ApprovalId: approval.GetApprovalId(), Decision: leapmuxv1.BrowserApprovalDecision_BROWSER_APPROVAL_DECISION_ALLOW_ONCE}), "the user allows page list")
	requireBrowserAllowed(t, <-done, "the agent may read")
	session, registered := manager.Registered(tabID)
	require.True(t, registered)
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
	assert.Empty(t, manager.BrowserPIDs(), "the page list needs no browser process")
}

func TestBrowserOwnerCloseWaitsForTheUsersRecordingStart(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-ordinary-record"
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	recording, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
		return browserLifetimeSession{browserSession: session, act: func(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
			close(recording)
			<-resume
			fake.session(tabID).setUserRecording(true)
			return session.Act(ctx, actor, req, options)
		}}
	}}
	started := make(chan *testResponseWriter, 1)
	go func() { started <- startLifetimeTestRecording(t, d, tabID) }()
	<-recording
	closed := make(chan *testResponseWriter, 1)
	go func() {
		closed <- callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	}()
	var answer *testResponseWriter
	eventuallyTrue(t, "close reaches the tab lifetime lock or returns", func() bool {
		select {
		case answer = <-closed:
			return true
		default:
			return browserTabLockUsers(svc, tabID) >= 2
		}
	})
	release()
	recordingResponse := <-started
	if answer == nil {
		answer = <-closed
	}
	requireBrowserAllowed(t, answer, "the owner closes the tab after recording starts")
	requireBrowserAllowed(t, recordingResponse, "the recording started before the close")
	assert.Nil(t, fake.session(tabID))
}

func TestBrowserPendingCloseRefusesRecordingBeforeItRetiresTheTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	const tabID = "b-close-before-record"
	key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	dirs := seedTabDirs(t, svc.DataDir, tabID)
	canceling, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication) error {
		close(canceling)
		<-resume
		return nil
	}

	closed := make(chan *testResponseWriter, 1)
	go func() {
		closed <- callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerTabServiceCloseTabProcedure,
			closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	}()
	<-canceling
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, creationCancelRequested, row.State)
	w := startLifetimeTestRecording(t, d, tabID)
	requireBrowserCode(t, w, codes.FailedPrecondition, "the browser tab is closing")
	require.Nil(t, fake.session(tabID), "the refused request registers no session")
	for _, dir := range dirs {
		assert.FileExists(t, filepath.Join(dir, "1", "file"), "cancellation admission preserves files until retirement")
	}
	release()
	requireBrowserAllowed(t, <-closed, "cancellation retires the tab")
	for _, dir := range dirs {
		assert.NoDirExists(t, dir)
	}
}

func startLifetimeTestRecording(t *testing.T, d *testServiceDispatcher, tabID string) *testResponseWriter {
	t.Helper()
	start := &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: tabID},
		Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}},
	}
	return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, start)
}

func TestBrowserDiscoveryRefusesAnObsoleteBindingRow(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-discovery-binding"
	require.NoError(t, svc.TabPayloads.Register(t.Context(), RegisterTabPayloadParams{UserID: "user-1", TabID: tabID, Payload: browserTabPayload("", "", "agent-tab")}))
	session := openBrowserSession(t, d, fake, tabID)
	caller := browserAgentCaller("agent-tab")
	stored, found, err := svc.readBrowserRow(t.Context(), caller, tabID)
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, stored.agentMayUse(caller.SourceTabID))
	requireBrowserAllowed(t, callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID}), "the user removes the binding")
	session.navigate("http://localhost:5173/after-unbind", nil)
	assert.Nil(t, svc.discoverBrowserTab(t.Context(), caller, browserActor(caller), stored))
}

type switchingBrowserInspection struct {
	browserSession
	switchPage func()
}

func (s switchingBrowserInspection) Snapshot(ctx context.Context, pageID string, q *leapmuxv1.BrowserSnapshotQuery) (*leapmuxv1.BrowserSnapshotResult, *leapmuxv1.BrowserTargetInfo, error) {
	result, target, err := s.browserSession.Snapshot(ctx, pageID, q)
	s.switchPage()
	return result, target, err
}

func TestBrowserInspectionReportsThePageItRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	const tabID = "b-inspected-page"
	registerStoredBrowserTab(t, svc, tabID, "")
	svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
		return switchingBrowserInspection{browserSession: session, switchPage: func() {
			s := fake.session(tabID)
			s.mu.Lock()
			defer s.mu.Unlock()
			s.state.Pages = append(s.state.Pages, &leapmuxv1.BrowserPage{PageId: "p2", Title: "Other page"})
			s.state.ActivePageId = "p2"
		}}
	}}
	method := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	w := callBrowser(t, d, browserUserCaller(), method, browserRequest(method, tabID))
	requireNoRejection(t, w)
	var resp leapmuxv1.InspectBrowserResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &resp))
	require.NotNil(t, resp.GetSnapshot())
	assert.Equal(t, "p1", resp.GetTarget().GetPageId())
	assert.Equal(t, "p2", fake.session(tabID).State().GetActivePageId())
}

func TestBrowserUploadKeepsABatchOnlyIfItMayHaveReachedChromium(t *testing.T) {
	t.Parallel()
	for _, dispatched := range []bool{false, true} {
		t.Run(map[bool]string{false: "refused before dispatch", true: "response canceled after dispatch"}[dispatched], func(t *testing.T) {
			t.Parallel()
			svc, d, fake := setupBrowserService(t)
			svc.DataDir = t.TempDir()
			wd := seedUploadingAgent(t, svc, "agent-tab")
			file := writeUploadFile(t, filepath.Join(wd, "sample.txt"), "sample")
			const tabID = "b-upload-rejected"
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			var copyPath string
			svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
				return browserLifetimeSession{browserSession: session, act: func(_ context.Context, _ browser.Actor, request *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
					copyPath = request.GetUpload().GetPaths()[0]
					assert.FileExists(t, copyPath)
					if dispatched {
						options.BeforeUploadDispatch()
						return nil, context.Canceled
					}
					return nil, &browser.ActionError{Message: "the file input is disabled"}
				}}
			}}
			w := actUpload(t, d, "agent-tab", tabID, file)
			if dispatched {
				requireBrowserCode(t, w, codes.Canceled, "context canceled")
				assert.FileExists(t, copyPath)
			} else {
				requireBrowserCode(t, w, codes.Aborted, "the file input is disabled")
				batches, err := os.ReadDir(filepath.Join(svc.DataDir, "browser", "uploads", tabID, "agent"))
				require.NoError(t, err)
				assert.Empty(t, batches)
			}
		})
	}
}
