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
	"github.com/leapmux/leapmux/internal/worker/channel"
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

func (s browserLifetimeSession) ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest, _ browser.ProvidedFilesResolver) error {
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
	ownerCall, releaseOwner := state.beginUse(t.Context(), owner, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, false, false)
	defer releaseOwner()
	foreignCall, releaseForeign := state.beginUse(t.Context(), foreignOwner, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, false, false)
	defer releaseForeign()
	unownedCall, releaseUnowned := state.beginUse(t.Context(), userid.UserID{}, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, false, false)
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

func TestBrowserInputRequiresMatchingOwner(t *testing.T) {
	t.Parallel()
	const tabID = "browser-input-owner"
	state := newBrowserTabState()
	owner := userid.MustNew("owner")
	state.rememberInputMeta(tabID, browserInputMeta{owner: owner})

	_, _, releaseOwner, ok := state.beginFastInputUse(t.Context(), owner, tabID)
	require.True(t, ok)
	releaseOwner()

	_, _, _, ok = state.beginFastInputUse(t.Context(), userid.MustNew("foreign-owner"), tabID)
	assert.False(t, ok, "a foreign caller must not reach the tab")

	_, _, _, ok = state.beginFastInputUse(t.Context(), userid.UserID{}, tabID)
	assert.False(t, ok, "a zero caller must not reach the tab")

	state.rememberInputMeta(tabID+"-nobody", browserInputMeta{})
	_, _, _, ok = state.beginFastInputUse(t.Context(), owner, tabID+"-nobody")
	assert.False(t, ok, "a selection stored for no owner authorizes nobody")
	_, _, _, ok = state.beginFastInputUse(t.Context(), userid.UserID{}, tabID+"-nobody")
	assert.False(t, ok, "a zero caller of a zero stored owner is refused")
}

func (s pausingBrowserControls) SetController(controller leapmuxv1.BrowserController) {
	s.beforeChange()
	s.browserSession.SetController(controller)
}

func TestBrowserControlCommitsBeforeAnArchiveCanSupersedeIt(t *testing.T) {
	t.Parallel()
	const tabID = "b-control-commit"
	request := &leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER}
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
		changed <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure, request)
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

	closeBrowserTabAndWait(t, svc, d, caller, closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	row, err := svc.Queries.GetTabCreation(t.Context(), db.GetTabCreationParams{UserID: "user-1", WorkerID: svc.WorkerID, TabID: tabID})
	require.NoError(t, err)
	assert.Equal(t, creationCanceled, row.State)
	assert.True(t, row.CancelAction.Valid)
	assert.False(t, session.UserIsRecording())
	assert.Nil(t, fake.session(tabID))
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
	closing := startCloseAs(t, d, t.Context(), browserUserCaller(), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	eventuallyTrue(t, "close waits for in-flight chooser staging", func() bool {
		if closing.finished(svc) {
			t.Fatalf("close finished before in-flight chooser staging unwound")
		}
		return browserTabMutationWaiters(svc, tabID) >= 1
	})
	release()
	requireBrowserAllowed(t, <-provided, "files reach the chooser")
	assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "the tab closes")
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

func browserTabMutationWaiters(svc *Service, tabID string) int {
	svc.browserTabs.mu.Lock()
	defer svc.browserTabs.mu.Unlock()
	if m := svc.browserTabs.mutations[tabID]; m != nil {
		return m.waiters
	}
	return 0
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
	closing := startCloseAs(t, d, t.Context(), browserAgentCaller("agent-tab"), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	eventuallyTrue(t, "close waits for in-flight recording start", func() bool {
		if closing.finished(svc) {
			t.Fatalf("close finished before in-flight recording start unwound")
		}
		return browserTabMutationWaiters(svc, tabID) >= 1
	})
	release()
	recordingResponse := <-started
	assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "the owner closes the tab after recording start finishes")
	// CloseTab canceled the in-flight use before waiting for Act to unwind, so
	// recordingResponse truthfully reports the tab closed.
	requireBrowserCode(t, recordingResponse, codes.NotFound, "the browser tab is closed")
	assert.Nil(t, fake.session(tabID))
}

func TestBrowserPendingCloseRefusesRecordingBeforeItRetiresTheTab(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	const tabID = "b-close-before-record"
	key := seedPendingBrowserCreation(t, svc, tabID, "agent-tab")
	row, err := svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	_, err = setCreationCancel(t.Context(), svc.Queries, row, keepWorktreeChoice, cancelUnpublished, false)
	require.NoError(t, err)
	registerStoredBrowserTab(t, svc, tabID, "agent-tab")
	dirs := seedTabDirs(t, svc.DataDir, tabID)
	canceling, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	svc.CancelTabPublication = func(context.Context, *leapmuxv1.TabPublication, leapmuxv1.TabPublicationCancellationMode) (leapmuxv1.TabPublicationCancellationOutcome, error) {
		close(canceling)
		<-resume
		return leapmuxv1.TabPublicationCancellationOutcome_TAB_PUBLICATION_CANCELLATION_OUTCOME_ADMITTED, nil
	}

	closing := startCloseAs(t, d, t.Context(), browserAgentCaller("agent-tab"), closeBrowserRequest(tabID, leapmuxv1.TabType_TAB_TYPE_BROWSER))
	<-canceling
	row, err = svc.Queries.GetTabCreation(t.Context(), key)
	require.NoError(t, err)
	require.Equal(t, creationCancelRequested, row.State)
	w := startLifetimeTestRecording(t, d, tabID)
	requireBrowserCode(t, w, codes.FailedPrecondition, "the browser tab is closing")
	require.Nil(t, fake.session(tabID), "the refused request registers no session")
	for _, dir := range dirs {
		assert.FileExists(t, filepath.Join(dir, "1", "file"), "cancellation admission preserves files until retirement")
	}
	release()
	assert.Equal(t, teardownConfirmed, closing.wait(t, svc).GetTeardownState(), "cancellation retires the tab")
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

type actionLockDeadlockSession struct {
	browserSession
	entered    chan struct{}
	unblock    chan struct{}
	unblockNow func()
}

func (s *actionLockDeadlockSession) Act(ctx context.Context, actor browser.Actor, req *leapmuxv1.ActOnBrowserRequest, options browser.ActionOptions) (*leapmuxv1.ActOnBrowserResponse, error) {
	close(s.entered)
	select {
	case <-s.unblock:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	return s.browserSession.Act(ctx, actor, req, options)
}

func (s *actionLockDeadlockSession) ProvideFiles(ctx context.Context, req *leapmuxv1.ProvideBrowserFilesRequest, resolve browser.ProvidedFilesResolver) error {
	close(s.entered)
	select {
	case <-s.unblock:
	case <-ctx.Done():
		return context.Cause(ctx)
	}
	return s.browserSession.ProvideFiles(ctx, req, resolve)
}

func (s *actionLockDeadlockSession) SetController(controller leapmuxv1.BrowserController) {
	s.browserSession.SetController(controller)
	s.unblockNow()
}

// Reproduces SWEEP-13: holding browserTabs.lock across session.Act (record
// start) or session.ProvideFiles (which acquire s.actionMu) deadlocks
// SetBrowserControl(USER) when an in-flight agent action holds s.actionMu.
func TestBrowserRecordStartAndProvideFilesDoNotDeadlockSetControl(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		invoke func(t *testing.T, d *testServiceDispatcher, tabID string) *testResponseWriter
	}{
		{
			name: "record start",
			invoke: func(t *testing.T, d *testServiceDispatcher, tabID string) *testResponseWriter {
				return startLifetimeTestRecording(t, d, tabID)
			},
		},
		{
			name: "provide files",
			invoke: func(t *testing.T, d *testServiceDispatcher, tabID string) *testResponseWriter {
				return callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure,
					&leapmuxv1.ProvideBrowserFilesRequest{TabId: tabID, ChooserId: "c1"})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			svc, d, fake := setupBrowserService(t)
			tabID := "b-deadlock-" + tc.name[:3]
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			entered, unblock := make(chan struct{}), make(chan struct{})
			unblockNow := sync.OnceFunc(func() { close(unblock) })
			defer unblockNow()
			svc.Browsers = browserLifetimeManager{fakeBrowserManager: fake, wrap: func(session browserSession) browserSession {
				return &actionLockDeadlockSession{browserSession: session, entered: entered, unblock: unblock, unblockNow: unblockNow}
			}}
			opDone := make(chan *testResponseWriter, 1)
			go func() { opDone <- tc.invoke(t, d, tabID) }()
			testutil.Receive(t, entered, "operation waits on actionMu")

			ctlDone := make(chan *testResponseWriter, 1)
			go func() {
				ctlDone <- callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure,
					&leapmuxv1.SetBrowserControlRequest{TabId: tabID, Controller: leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER})
			}()
			select {
			case w := <-ctlDone:
				requireBrowserAllowed(t, w, "SetBrowserControl must not deadlock on browserTabs.lock")
			case <-time.After(2 * time.Second):
				unblockNow()
				t.Fatal("SetBrowserControl deadlocked waiting on browserTabs.lock held across actionMu")
			}
			requireBrowserAllowed(t, testutil.Receive(t, opDone, "operation finishes after SetBrowserControl"), "operation completes")
		})
	}
}

type backpressuredStreamWriter struct {
	channel.ResponseWriter
	unblock chan struct{}
}

func (w *backpressuredStreamWriter) SendStream(ctx context.Context, _ *leapmuxv1.InnerStreamMessage) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.unblock:
		return nil
	}
}

// Reproduces WRAPPERS-24: browserWatchSender must not block indefinitely sending
// {End: true} through context.Background() on a backpressured channel.
func TestBrowserWatchSender_FinalEndDoesNotBlockOnBackpressuredChannel(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	unblock := make(chan struct{})
	defer close(unblock)
	sender := browserWatchSender{
		ResponseWriter: &backpressuredStreamWriter{ResponseWriter: newTestWriter(), unblock: unblock},
		ctx:            ctx,
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = sender.SendStream(context.Background(), &leapmuxv1.InnerStreamMessage{End: true})
	}()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("browserWatchSender blocked indefinitely sending final End frame on a backpressured channel")
	}
}

func TestBrowserWatchSender_PreservesErrorDomain(t *testing.T) {
	t.Parallel()
	inner := newTestWriter()
	sender := browserWatchSender{
		ResponseWriter: inner,
		ctx:            t.Context(),
	}
	require.NoError(t, sender.SendErrorWithDetails(
		int32(codes.FailedPrecondition),
		"browser paused",
		leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER,
		leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED,
	))
	require.Len(t, inner.errors, 1)
	assert.Equal(t, int32(codes.FailedPrecondition), inner.errors[0].code)
	assert.Equal(t, "browser paused", inner.errors[0].message)
	assert.Equal(t, leapmuxv1.RpcErrorDomain_RPC_ERROR_DOMAIN_BROWSER, inner.errors[0].domain)
	assert.Equal(t, leapmuxv1.RpcErrorReason_RPC_ERROR_REASON_BROWSER_ARCHIVED, inner.errors[0].reason)
}

func TestBrowserHandBackRefusesAChangedBinding(t *testing.T) {
	t.Parallel()

	svc, dispatcher, fake := setupBrowserService(t)
	const tabID = "handback-race"
	registerStoredBrowserTab(t, svc, tabID, "old-attempt")
	caller := browserUserCaller()
	call, _, err := svc.resolveBrowserTabCore(t.Context(), caller, tabID, leapmuxv1.Scope_SCOPE_BROWSER_WRITE, false)
	require.NoError(t, err)
	defer call.release()

	// Hand Back holds the resolved session but has not acquired the mutation lock.
	w := callBrowser(t, dispatcher, caller, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure,
		&leapmuxv1.BindBrowserTabRequest{TabId: tabID, AgentId: "replacement"})
	requireBrowserAllowed(t, w, "the new binding")
	fake.session(tabID).SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)

	reply := newTestWriter()
	svc.setResolvedBrowserControl(call, caller, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, reply)
	requireBrowserCode(t, reply, codes.FailedPrecondition, "the browser tab binding changed")
	assert.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER, fake.session(tabID).Controller())
}
