package service

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	v1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/testutil"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/browser"
	"github.com/leapmux/leapmux/internal/worker/channel"
	db "github.com/leapmux/leapmux/internal/worker/generated/db"
	"github.com/leapmux/leapmux/internal/worker/mediarecord"
)

func TestBrowserProfileLifecycle(t *testing.T) {
	t.Parallel()
	svc, d, _ := setupBrowserService(t)
	owner := browserUserCaller()
	const create = leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure
	const list = leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure
	const rename = leapmuxv1connect.WorkerBrowserServiceUpdateBrowserProfileProcedure
	const remove = leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure
	w := callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "  "})
	requireBrowserCode(t, w, codes.InvalidArgument, "profile name")
	w = callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "Work"})
	created := &v1.CreateBrowserProfileResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), created))
	id := created.GetProfile().GetId()
	require.NotEmpty(t, id)
	requireBrowserCode(t, callBrowser(t, d, owner, create, &v1.CreateBrowserProfileRequest{Name: "Work"}), codes.AlreadyExists, "")
	w = callBrowser(t, d, owner, rename, &v1.UpdateBrowserProfileRequest{ProfileId: id, Name: "Renamed"})
	updated := &v1.UpdateBrowserProfileResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), updated))
	assert.Equal(t, "Renamed", updated.GetProfile().GetName())

	open := func(tabID string) *testResponseWriter {
		p := browserTabPayload("", "", "")
		p.GetBrowser().ProfileId = id
		return callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, p))
	}
	requireNoRejection(t, open("profile-tab"))
	requireBrowserCode(t, open("profile-other"), codes.FailedPrecondition, "reserved")
	requireNoBrowserTab(t, svc, "profile-other")
	w = callBrowser(t, d, owner, list, &v1.ListBrowserProfilesRequest{})
	listed := &v1.ListBrowserProfilesResponse{}
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), listed))
	require.Len(t, listed.GetProfiles(), 1)
	assert.Equal(t, "profile-tab", listed.GetProfiles()[0].GetActiveTabId())

	requireBrowserCode(t, callBrowser(t, d, owner, remove, &v1.DeleteBrowserProfileRequest{ProfileId: id}), codes.FailedPrecondition, "close the browser tab")
	tab := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_BROWSER, TabId: "profile-tab"}
	_, err := svc.closeRetiredTabForCaller(t.Context(), owner, tab, worktreeCloseChoice{})
	require.NoError(t, err)
	requireNoRejection(t, callBrowser(t, d, owner, remove, &v1.DeleteBrowserProfileRequest{ProfileId: id}))
	w = callBrowser(t, d, owner, list, &v1.ListBrowserProfilesRequest{})
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), listed))
	require.Empty(t, listed.GetProfiles())

	// Zero-ID denial: isBrowserProfileOwner denies zero caller and zero RegisteredBy (even when both are zero).
	zeroOwner := browserUserCaller()
	zeroOwner.UserID = userid.UserID{}
	assert.False(t, svc.isBrowserProfileOwner(zeroOwner))
	requireBrowserCode(t, callBrowser(t, d, zeroOwner, list, &v1.ListBrowserProfilesRequest{}), codes.PermissionDenied, "")
	unownedSvc, _, _ := setupBrowserService(t)
	unownedSvc.owner.Store(nil)
	require.True(t, unownedSvc.RegisteredBy().IsZero())
	assert.False(t, unownedSvc.isBrowserProfileOwner(zeroOwner), "zero caller must not match zero RegisteredBy")
	assert.False(t, unownedSvc.isBrowserProfileOwner(owner), "owned caller must not match zero RegisteredBy")
}

func TestBrowserProfileLiveAccessFollowsExactBinding(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	svc.LocateBrowserAgent = func(_ context.Context, _ userid.UserID, _ string) (string, error) {
		return "worker-2", nil
	}
	const profileID = "profile-1"
	const tabID = "profile-tab"
	const agentID = "agent-1"
	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Work",
	})
	require.NoError(t, err)
	payload := browserTabPayload("", "", agentID)
	payload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, payload)))

	agent := browserRelayedCaller(agentID)
	agent.Agents = []channel.CallingAgent{{ID: agentID}}
	inspect := leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	requireBrowserCode(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	require.Empty(t, fake.registrations())
	require.Empty(t, listBrowserTabs(t, d, agent))
	_, err = svc.TabPayloads.getForCaller(t.Context(), agent, tabID)
	require.ErrorIs(t, err, ErrTabPayloadNotFound)

	session := openBrowserSession(t, d, fake, tabID)
	session.mu.Lock()
	session.state.ProfileSessionId = "generation-1"
	session.mu.Unlock()
	grant := &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agentID, ExpectedProfileSessionId: "generation-1",
	}
	handBack := leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure
	requireNoRejection(t, callBrowser(t, d, owner, handBack, grant))
	requireNoRejection(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)))
	wrongWorker := agent
	wrongWorker.RelayWorkerID = "worker-3"
	requireBrowserCode(t, callBrowser(t, d, wrongWorker, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	require.Len(t, listBrowserTabs(t, d, agent), 1)

	call, _, err := svc.resolveBrowserTabCore(t.Context(), agent, tabID, v1.Scope_SCOPE_BROWSER_READ, false)
	require.NoError(t, err)
	defer call.release()
	requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &v1.BindBrowserTabRequest{TabId: tabID, AgentId: "different"}))
	assert.ErrorIs(t, context.Cause(call.ctx), errBrowserProfileAccess)
	requireBrowserCode(t, callBrowser(t, d, owner, handBack, grant), codes.FailedPrecondition, "changed")
	requireBrowserCode(t, callBrowser(t, d, agent, inspect, browserRequest(inspect, tabID)), codes.PermissionDenied, "handed back")
	assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
}

type profileHookBrowserManager struct {
	*fakeBrowserManager
	onRemoveProfile       func(context.Context, string) error
	onWaitProfileInactive func(context.Context, string) error
}

func (m *profileHookBrowserManager) RemoveProfile(ctx context.Context, profileID string) error {
	if m.onRemoveProfile != nil {
		return m.onRemoveProfile(ctx, profileID)
	}
	return m.fakeBrowserManager.RemoveProfile(ctx, profileID)
}

func (m *profileHookBrowserManager) WaitProfileInactive(ctx context.Context, profileID string) error {
	if m.onWaitProfileInactive != nil {
		return m.onWaitProfileInactive(ctx, profileID)
	}
	return m.fakeBrowserManager.WaitProfileInactive(ctx, profileID)
}

func localProfileAgentCaller(agentID string) channel.Caller {
	caller := browserAgentCaller(agentID)
	caller.SourceTabType = v1.TabType_TAB_TYPE_AGENT
	caller.Agents = []channel.CallingAgent{{ID: agentID}}
	return caller
}

func startBrowserWatchStream(t *testing.T, d *testServiceDispatcher, caller channel.Caller, tabID string) (*testResponseWriter, <-chan struct{}) {
	t.Helper()
	w := newTestWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		dispatchBrowserCaller(d, caller, leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure,
			browserRequest(leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure, tabID), w)
	}()
	eventuallyTrue(t, "initial WatchBrowser stream frame", func() bool {
		select {
		case <-done:
			return true
		default:
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		return len(w.streams) > 0 || len(w.errors) > 0
	})
	return w, done
}

func seedProfiledFailoverFixture(t *testing.T, svc *Service, owner userid.UserID, oldAgentID, newAgentID string) db.AgentFailover {
	t.Helper()
	ctx := t.Context()
	svc.HubAuthorityID = "failover-hub"
	for _, agentID := range []string{oldAgentID, newAgentID} {
		require.NoError(t, svc.Queries.CreateAgent(ctx, db.CreateAgentParams{
			ID:            agentID,
			WorkingDir:    t.TempDir(),
			AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE,
		}))
	}
	failoverID := "failover-" + oldAgentID + "-" + newAgentID
	require.NoError(t, svc.Queries.CreateAgentFailover(ctx, db.CreateAgentFailoverParams{
		ID:             failoverID,
		RequestID:      "req-" + failoverID,
		OwnerUserID:    owner.String(),
		WorkerID:       svc.WorkerID,
		HubAuthorityID: svc.HubAuthorityID,
		OldAgentID:     oldAgentID,
		NewAgentID:     newAgentID,
		TargetProvider: int64(v1.AgentProvider_AGENT_PROVIDER_CLAUDE_CODE),
		State:          failoverReplaced,
		RequestPayload: []byte("fixture"),
	}))
	row, err := svc.Queries.GetAgentFailoverByRequestID(ctx, db.GetAgentFailoverByRequestIDParams{
		OwnerUserID:    owner.String(),
		WorkerID:       svc.WorkerID,
		HubAuthorityID: svc.HubAuthorityID,
		RequestID:      "req-" + failoverID,
	})
	require.NoError(t, err)
	return row
}

func TestBrowserProfileProtectionsRefusals(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	owner := browserUserCaller()
	svc.LocateBrowserAgent = func(_ context.Context, _ userid.UserID, _ string) (string, error) {
		return svc.WorkerID, nil
	}

	const registerProc = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	const setControlProc = leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure
	const actProc = leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	const cdpProc = leapmuxv1connect.WorkerBrowserServiceOpenBrowserCdpEndpointProcedure

	const profileID = "profile-prot"
	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Protected",
	})
	require.NoError(t, err)

	// Offline preview + persistent profile is refused at tab registration.
	offlinePayload := browserTabPayload("", "", "")
	offlinePayload.GetBrowser().ProfileId = profileID
	offlinePayload.GetBrowser().Offline = true
	requireBrowserCode(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("profile-offline-tab", offlinePayload)),
		codes.InvalidArgument, "offline")

	// Unbound profiled tab refuses Hand Back (SetBrowserControl(AGENT)).
	unboundPayload := browserTabPayload("", "", "")
	unboundPayload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("profile-unbound-tab", unboundPayload)))
	unboundSession := openBrowserSession(t, d, fake, "profile-unbound-tab")
	unboundSession.mu.Lock()
	unboundSession.state.ProfileSessionId = "gen-unbound"
	unboundSession.mu.Unlock()
	requireBrowserCode(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: "profile-unbound-tab", Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedProfileSessionId: "gen-unbound",
	}), codes.FailedPrecondition, "changed")
	_, err = svc.closeRetiredTabForCaller(t.Context(), owner, &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_BROWSER, TabId: "profile-unbound-tab"}, worktreeCloseChoice{})
	require.NoError(t, err)

	// Open a bound profiled tab for upload and turn-taking refusal checks.
	const tabID = "profile-prot-tab"
	const agentID = "agent-prot"
	wd := seedUploadingAgent(t, svc, agentID)
	boundPayload := browserTabPayload("", "", agentID)
	boundPayload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest(tabID, boundPayload)))
	session := openBrowserSession(t, d, fake, tabID)
	session.mu.Lock()
	session.state.ProfileSessionId = "gen-prot"
	session.mu.Unlock()

	localAgent := localProfileAgentCaller(agentID)
	localFile := writeUploadFile(t, filepath.Join(wd, "ok.png"), "png")
	outsideFile := writeUploadFile(t, filepath.Join(t.TempDir(), "secret.txt"), "secret")
	symlinkFile := filepath.Join(wd, "escape.txt")
	require.NoError(t, os.Symlink(outsideFile, symlinkFile))
	bigFile := filepath.Join(wd, "big.bin")
	bf, err := os.Create(bigFile)
	require.NoError(t, err)
	require.NoError(t, bf.Truncate(65<<20))
	require.NoError(t, bf.Close())

	// Under user control (before handoff), agent ActOnBrowser, Upload, and OpenCDPEndpoint are refused.
	requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, browserRequest(actProc, tabID)), codes.PermissionDenied, "handed back")
	requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, uploadRequest(tabID, localFile)), codes.PermissionDenied, "handed back")
	requireBrowserCode(t, callBrowser(t, d, localAgent, cdpProc, browserRequest(cdpProc, tabID)), codes.PermissionDenied, "handed back")
	// Even the owner's OpenCDPEndpoint is refused while user controls the tab.
	requireBrowserCode(t, callBrowser(t, d, owner, cdpProc, browserRequest(cdpProc, tabID)), codes.FailedPrecondition, "user controls")

	// Hand back to the bound local agent.
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agentID, ExpectedProfileSessionId: "gen-prot",
	}))

	// Agent upload without file:read scope is refused.
	agentNoFileRead := localAgent
	agentNoFileRead.Scopes = mustScopes("browser:write").Close()
	assert.Contains(t, requireRejection(t, callBrowser(t, d, agentNoFileRead, actProc, uploadRequest(tabID, localFile)), codes.PermissionDenied).message, "file:read")

	// Agent upload refuses paths outside working directory, symlinks escaping it, and oversized files.
	for _, badPath := range []string{outsideFile, symlinkFile, bigFile, "relative.txt"} {
		requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, uploadRequest(tabID, badPath)), codes.FailedPrecondition, "")
	}

	// Agent upload refuses batches exceeding maxAgentUploadFiles.
	tooMany := make([]string, maxAgentUploadFiles+1)
	for i := range tooMany {
		tooMany[i] = localFile
	}
	requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, uploadRequest(tabID, tooMany...)), codes.FailedPrecondition, "at most")
	assert.Empty(t, session.actions(), "no refused upload reaches the profiled session")

	// A valid upload within the agent's working directory succeeds when handed back.
	requireBrowserAllowed(t, callBrowser(t, d, localAgent, actProc, uploadRequest(tabID, localFile)), "valid agent upload on profiled tab")
	require.Len(t, session.actions(), 1)

	// Reclaiming control revokes the live grant, ends an active delegated stream, and refuses further agent actions/uploads/CDP.
	streamWriter, streamDone := startBrowserWatchStream(t, d, localAgent, tabID)
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_USER,
	}))
	select {
	case <-streamDone:
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("delegated WatchBrowser stream did not end on SetBrowserControl(USER)")
	}
	frames := streamWriter.streamsSnapshot()
	require.NotEmpty(t, frames)
	assert.True(t, frames[len(frames)-1].GetEnd())
	assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
	requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, uploadRequest(tabID, localFile)), codes.PermissionDenied, "handed back")
	requireBrowserCode(t, callBrowser(t, d, localAgent, actProc, browserRequest(actProc, tabID)), codes.PermissionDenied, "handed back")
	requireBrowserCode(t, callBrowser(t, d, localAgent, cdpProc, browserRequest(cdpProc, tabID)), codes.PermissionDenied, "handed back")

	// Runtime NavigateUrl refusal on a profile-backed tab through the real browser.Manager URL validator (no live Chromium needed).
	realMgr, err := browser.NewManager(browser.ManagerConfig{
		Locate:   browser.LocateConfig{DataDir: svc.DataDir},
		Recorder: mediarecord.NewRecorder(mediarecord.Config{}),
	})
	require.NoError(t, err)
	t.Cleanup(func() { realMgr.Shutdown(0) })
	svc.SetBrowserManager(realMgr)
	for _, badURL := range []string{
		"javascript:alert(1)",
		"file:///etc/passwd",
		"data:text/html,hi",
		"https://doc-1.doc.leapmux.internal/index.html",
	} {
		w := callBrowser(t, d, owner, actProc, &v1.ActOnBrowserRequest{
			Target: &v1.BrowserTarget{TabId: tabID},
			Action: &v1.ActOnBrowserRequest_NavigateUrl{NavigateUrl: badURL},
		})
		requireBrowserCode(t, w, codes.InvalidArgument, "not allowed")
	}
}

func TestBrowserProfileReservationConcurrencyAndArchiveStoppingDelete(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	const createProc = leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure
	const removeProc = leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure
	const registerProc = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure

	createProfile := func(name string) string {
		t.Helper()
		w := callBrowser(t, d, owner, createProc, &v1.CreateBrowserProfileRequest{Name: name})
		var resp v1.CreateBrowserProfileResponse
		require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &resp))
		return resp.GetProfile().GetId()
	}
	openProfileTab := func(profileID, tabID string) *testResponseWriter {
		p := browserTabPayload("", "", "")
		p.GetBrowser().ProfileId = profileID
		return callBrowser(t, d, owner, registerProc, registerBrowserRequest(tabID, p))
	}

	// 1. Hold a reservation while racing concurrent second opens and deletes.
	profileID := createProfile("Held")
	requireNoRejection(t, openProfileTab(profileID, "profile-held-1"))

	const racers = 4
	openResults := make([]*testResponseWriter, racers)
	deleteResults := make([]*testResponseWriter, racers)
	var wg sync.WaitGroup
	for i := range racers {
		wg.Go(func() {
			openResults[i] = openProfileTab(profileID, fmt.Sprintf("profile-race-%d", i))
		})
		wg.Go(func() {
			deleteResults[i] = callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: profileID})
		})
	}
	wg.Wait()
	for i := range racers {
		requireBrowserCode(t, openResults[i], codes.FailedPrecondition, "reserved")
		requireNoBrowserTab(t, svc, fmt.Sprintf("profile-race-%d", i))
		requireBrowserCode(t, deleteResults[i], codes.FailedPrecondition, "close the browser tab")
	}

	// 2. Race two concurrent opens on an idle profile: exactly one wins.
	idleProfileID := createProfile("RaceIdle")
	var wA, wB *testResponseWriter
	var raceWG sync.WaitGroup
	raceWG.Go(func() { wA = openProfileTab(idleProfileID, "idle-race-a") })
	raceWG.Go(func() { wB = openProfileTab(idleProfileID, "idle-race-b") })
	raceWG.Wait()
	aErr, bErr := browserAnswerError(wA), browserAnswerError(wB)
	require.True(t, (aErr.code == 0) != (bErr.code == 0), "expected exactly one winner; a=%+v b=%+v", aErr, bErr)
	if aErr.code != 0 {
		assert.Equal(t, int32(codes.FailedPrecondition), aErr.code)
		requireNoBrowserTab(t, svc, "idle-race-a")
	} else {
		assert.Equal(t, int32(codes.FailedPrecondition), bErr.code)
		requireNoBrowserTab(t, svc, "idle-race-b")
	}

	// 3. Deny deletion while the tab is archived (and after unarchiving while still open).
	tabIdent := &v1.TabIdent{TabType: v1.TabType_TAB_TYPE_BROWSER, TabId: "profile-held-1"}
	_, err := svc.ApplyTabArchiveState(t.Context(), v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ARCHIVED, owner.UserID, []*v1.TabIdent{tabIdent})
	require.NoError(t, err)
	requireBrowserCode(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: profileID}), codes.FailedPrecondition, "close the browser tab")
	_, err = svc.ApplyTabArchiveState(t.Context(), v1.WorkspaceArchiveState_WORKSPACE_ARCHIVE_STATE_ACTIVE, owner.UserID, []*v1.TabIdent{tabIdent})
	require.NoError(t, err)
	requireBrowserCode(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: profileID}), codes.FailedPrecondition, "close the browser tab")

	// 4. Deny deletion (and reopen) while the tab is stopping (releasing reservation held until process teardown finishes).
	waitEntered := make(chan struct{})
	releaseWait := make(chan struct{})
	var enteredOnce sync.Once
	svc.Browsers = &profileHookBrowserManager{
		fakeBrowserManager: fake,
		onWaitProfileInactive: func(ctx context.Context, id string) error {
			if id == profileID {
				enteredOnce.Do(func() { close(waitEntered) })
				select {
				case <-releaseWait:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		},
	}
	closeDone := make(chan error, 1)
	go func() {
		_, closeErr := svc.closeRetiredTabForCaller(t.Context(), owner, tabIdent, worktreeCloseChoice{})
		closeDone <- closeErr
	}()
	select {
	case <-waitEntered:
	case <-testutil.DeadlineContext(t).Done():
		t.Fatal("close did not reach WaitProfileInactive")
	}

	requireBrowserCode(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: profileID}), codes.FailedPrecondition, "close the browser tab")
	requireBrowserCode(t, openProfileTab(profileID, "profile-while-stopping"), codes.FailedPrecondition, "reserved")
	requireNoBrowserTab(t, svc, "profile-while-stopping")

	close(releaseWait)
	require.NoError(t, <-closeDone)
	requireNoRejection(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: profileID}))
}

func TestBrowserProfileDeleteFailureRecoveryAndRetirementCrashRecovery(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	const createProc = leapmuxv1connect.WorkerBrowserServiceCreateBrowserProfileProcedure
	const listProc = leapmuxv1connect.WorkerBrowserServiceListBrowserProfilesProcedure
	const removeProc = leapmuxv1connect.WorkerBrowserServiceDeleteBrowserProfileProcedure
	const registerProc = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure

	var mu sync.Mutex
	removeErr := errors.New("injected directory removal failure")
	waitErr := errors.New("injected process still active")
	svc.Browsers = &profileHookBrowserManager{
		fakeBrowserManager: fake,
		onRemoveProfile: func(_ context.Context, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			return removeErr
		},
		onWaitProfileInactive: func(_ context.Context, _ string) error {
			mu.Lock()
			defer mu.Unlock()
			return waitErr
		},
	}

	// 1. Directory removal failure keeps deletion visible/retryable, refuses opens, and recovers on restart.
	w := callBrowser(t, d, owner, createProc, &v1.CreateBrowserProfileRequest{Name: "RetryDelete"})
	var created v1.CreateBrowserProfileResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &created))
	delID := created.GetProfile().GetId()

	requireBrowserCode(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: delID}), codes.Internal, "injected directory removal failure")
	row, err := svc.Queries.GetBrowserProfile(t.Context(), db.GetBrowserProfileParams{OwnerUserID: owner.UserID.String(), ID: delID})
	require.NoError(t, err)
	assert.True(t, row.Deleting)

	openDeleting := browserTabPayload("", "", "")
	openDeleting.GetBrowser().ProfileId = delID
	requireBrowserCode(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("tab-on-deleting", openDeleting)), codes.NotFound, "unavailable")

	// Restart recovery resumes deletion once RemoveProfile succeeds.
	mu.Lock()
	removeErr = nil
	mu.Unlock()
	svc.recoverBrowserProfileDeletions(t.Context())
	_, err = svc.Queries.GetBrowserProfile(t.Context(), db.GetBrowserProfileParams{OwnerUserID: owner.UserID.String(), ID: delID})
	require.ErrorIs(t, err, sql.ErrNoRows)

	// 2. Crash after payload retirement before post-commit teardown leaves releasing=true until restart confirms teardown.
	w = callBrowser(t, d, owner, createProc, &v1.CreateBrowserProfileRequest{Name: "CrashAfterRetire"})
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &created))
	crashID := created.GetProfile().GetId()
	openCrash := browserTabPayload("", "", "")
	openCrash.GetBrowser().ProfileId = crashID
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("crash-tab", openCrash)))

	// Simulate the retirement transaction committing and the Worker crashing before releaseRetiredBrowserProfile runs.
	require.NoError(t, svc.inTransaction(t.Context(), func(tx *sql.Tx) error {
		kind, revokeErr := revokeTabPayloadRow(t.Context(), svc.Queries.WithTx(tx), owner.UserID.String(), "crash-tab", false)
		if revokeErr != nil {
			return revokeErr
		}
		assert.Equal(t, v1.TabType_TAB_TYPE_BROWSER, kind)
		return nil
	}))
	_, err = svc.Queries.GetWorkerTabPayload(t.Context(), db.GetWorkerTabPayloadParams{UserID: owner.UserID.String(), TabID: "crash-tab"})
	require.ErrorIs(t, err, sql.ErrNoRows)
	res, err := svc.Queries.GetBrowserProfileReservation(t.Context(), db.GetBrowserProfileReservationParams{OwnerUserID: owner.UserID.String(), ProfileID: crashID})
	require.NoError(t, err)
	assert.True(t, res.Releasing)

	// While WaitProfileInactive fails, recovery keeps the reservation locked against opens and deletion.
	svc.recoverBrowserProfileDeletions(t.Context())
	requireBrowserCode(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: crashID}), codes.FailedPrecondition, "close the browser tab")
	reopenCrash := browserTabPayload("", "", "")
	reopenCrash.GetBrowser().ProfileId = crashID
	requireBrowserCode(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("crash-reopen", reopenCrash)), codes.FailedPrecondition, "reserved")

	// Once WaitProfileInactive succeeds, restart recovery releases the reservation and deletion succeeds.
	mu.Lock()
	waitErr = nil
	mu.Unlock()
	svc.recoverBrowserProfileDeletions(t.Context())
	_, err = svc.Queries.GetBrowserProfileReservation(t.Context(), db.GetBrowserProfileReservationParams{OwnerUserID: owner.UserID.String(), ProfileID: crashID})
	require.ErrorIs(t, err, sql.ErrNoRows)
	requireNoRejection(t, callBrowser(t, d, owner, removeProc, &v1.DeleteBrowserProfileRequest{ProfileId: crashID}))
	w = callBrowser(t, d, owner, listProc, &v1.ListBrowserProfilesRequest{})
	var listed v1.ListBrowserProfilesResponse
	require.NoError(t, proto.Unmarshal(lastResponsePayload(t, w), &listed))
	assert.Empty(t, listed.GetProfiles())
}

func TestBrowserProfileHandBackPausedBeforeGuardRacesRebindAndFailover(t *testing.T) {
	t.Parallel()
	for _, cause := range []string{"rebind", "failover"} {
		t.Run(cause, func(t *testing.T) {
			t.Parallel()
			svc, d, fake := setupBrowserService(t)
			owner := browserUserCaller()
			svc.LocateBrowserAgent = func(_ context.Context, _ userid.UserID, _ string) (string, error) {
				return "worker-2", nil
			}
			const profileID = "profile-race"
			const tabID = "profile-race-tab"
			const oldAgentID = "agent-old"
			const newAgentID = "agent-new"

			_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
				ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Race",
			})
			require.NoError(t, err)
			payload := browserTabPayload("", "", oldAgentID)
			payload.GetBrowser().ProfileId = profileID
			requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, payload)))
			session := openBrowserSession(t, d, fake, tabID)
			session.mu.Lock()
			session.state.ProfileSessionId = "gen-1"
			session.mu.Unlock()

			// Resolve the owner's Hand Back call and pause before setResolvedBrowserControl acquires lockBrowserMutation.
			handBackWriter := newTestWriter()
			call, ok := svc.resolveBrowserCall(t.Context(), owner, browserCallRequest{
				tabID: tabID, scope: v1.Scope_SCOPE_BROWSER_WRITE,
			}, handBackWriter)
			require.True(t, ok)
			defer call.release()
			call.expectedProfileAgent = oldAgentID
			call.expectedProfileGeneration = "gen-1"

			if cause == "rebind" {
				requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure, &v1.BindBrowserTabRequest{
					TabId: tabID, AgentId: newAgentID,
				}))
			} else {
				failoverRow := seedProfiledFailoverFixture(t, svc, owner.UserID, oldAgentID, newAgentID)
				require.NoError(t, svc.transferFailoverState(t.Context(), failoverRow, &v1.FailoverAgentResponse{ReplacedAgentId: oldAgentID}))
			}

			// Resume Hand Back into the guard: it rereads the changed binding and refuses.
			svc.setResolvedBrowserControl(call, owner, v1.BrowserController_BROWSER_CONTROLLER_AGENT, handBackWriter)
			requireBrowserCode(t, handBackWriter, codes.FailedPrecondition, "changed")
			assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())

			for _, id := range []string{oldAgentID, newAgentID} {
				agentCaller := browserRelayedCaller(id)
				agentCaller.Agents = []channel.CallingAgent{{ID: id}}
				requireBrowserCode(t, callBrowser(t, d, agentCaller, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure,
					browserRequest(leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, tabID)), codes.PermissionDenied, "handed back")
			}
		})
	}
}

func TestBrowserProfileStreamTerminationOnReclaimSuspendReopenAndRebindFailover(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	svc.LocateBrowserAgent = func(_ context.Context, _ userid.UserID, _ string) (string, error) {
		return "worker-2", nil
	}
	const profileID = "profile-streams"
	const tabID = "profile-streams-tab"
	const agent1ID = "agent-1"
	const agent2ID = "agent-2"
	const agent3ID = "agent-3"

	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Streams",
	})
	require.NoError(t, err)
	payload := browserTabPayload("", "", agent1ID)
	payload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure, registerBrowserRequest(tabID, payload)))
	session := openBrowserSession(t, d, fake, tabID)
	session.mu.Lock()
	session.state.ProfileSessionId = "gen-1"
	session.mu.Unlock()

	agentCaller := func(id string) channel.Caller {
		c := browserRelayedCaller(id)
		c.Agents = []channel.CallingAgent{{ID: id}}
		return c
	}
	agent1, agent2, agent3 := agentCaller(agent1ID), agentCaller(agent2ID), agentCaller(agent3ID)
	const inspectProc = leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure
	const actProc = leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure
	const watchProc = leapmuxv1connect.WorkerBrowserServiceWatchBrowserProcedure
	const setControlProc = leapmuxv1connect.WorkerBrowserServiceSetBrowserControlProcedure
	const bindProc = leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure
	const inputProc = leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure

	assertDenied := func(caller channel.Caller, label string) {
		t.Helper()
		requireBrowserCode(t, callBrowser(t, d, caller, inspectProc, browserRequest(inspectProc, tabID)), codes.PermissionDenied, "handed back")
		requireBrowserCode(t, callBrowser(t, d, caller, actProc, browserRequest(actProc, tabID)), codes.PermissionDenied, "handed back")
		requireBrowserCode(t, callBrowser(t, d, caller, watchProc, browserRequest(watchProc, tabID)), codes.PermissionDenied, "handed back")
		assert.Empty(t, listBrowserTabs(t, d, caller), label)
	}
	waitStreamEnded := func(w *testResponseWriter, done <-chan struct{}, label string) {
		t.Helper()
		select {
		case <-done:
		case <-testutil.DeadlineContext(t).Done():
			t.Fatalf("delegated stream did not end on %s", label)
		}
		frames := w.streamsSnapshot()
		require.NotEmpty(t, frames, label)
		assert.True(t, frames[len(frames)-1].GetEnd(), label)
	}

	// Before handoff: agent cannot observe or operate.
	assertDenied(agent1, "before handoff")

	// Hand back, open stream, then reclaim control -> stream ends, no auto-reconnect.
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agent1ID, ExpectedProfileSessionId: "gen-1",
	}))
	wReclaim, doneReclaim := startBrowserWatchStream(t, d, agent1, tabID)
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_USER,
	}))
	waitStreamEnded(wReclaim, doneReclaim, "reclaim")
	assertDenied(agent1, "after reclaim")

	// Hand back, open stream, then suspend and reopen -> stream ends and stays denied after reopen.
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agent1ID, ExpectedProfileSessionId: "gen-1",
	}))
	wSuspend, doneSuspend := startBrowserWatchStream(t, d, agent1, tabID)
	fake.SuspendSession(tabID)
	waitStreamEnded(wSuspend, doneSuspend, "suspend")
	assertDenied(agent1, "after suspend")

	// Reopen with a new profile session generation: agent remains denied and stale generation hand-back fails.
	session.mu.Lock()
	session.state.Status = v1.BrowserSessionStatus_BROWSER_SESSION_STATUS_READY
	session.state.ProfileSessionId = "gen-2"
	session.mu.Unlock()
	assertDenied(agent1, "after reopen")
	requireBrowserCode(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agent1ID, ExpectedProfileSessionId: "gen-1",
	}), codes.FailedPrecondition, "changed")

	// Hand back on gen-2, open stream, then rebind via BindBrowserTab -> stream ends, neither old nor new agent has access, owner operates immediately.
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agent1ID, ExpectedProfileSessionId: "gen-2",
	}))
	wRebind, doneRebind := startBrowserWatchStream(t, d, agent1, tabID)
	requireNoRejection(t, callBrowser(t, d, owner, bindProc, &v1.BindBrowserTabRequest{TabId: tabID, AgentId: agent2ID}))
	waitStreamEnded(wRebind, doneRebind, "rebind")
	assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
	assertDenied(agent1, "old agent after rebind")
	assertDenied(agent2, "new agent after rebind")
	requireBrowserAllowed(t, callBrowser(t, d, owner, actProc, browserRequest(actProc, tabID)), "owner act immediately after rebind")
	requireBrowserAllowed(t, callBrowser(t, d, owner, inputProc, browserRequest(inputProc, tabID)), "owner input immediately after rebind")

	// Hand back to agent2, open stream, then transfer binding via failover to agent3 -> stream ends, neither old nor new agent has access, owner operates immediately.
	failoverRow := seedProfiledFailoverFixture(t, svc, owner.UserID, agent2ID, agent3ID)
	requireNoRejection(t, callBrowser(t, d, owner, setControlProc, &v1.SetBrowserControlRequest{
		TabId: tabID, Controller: v1.BrowserController_BROWSER_CONTROLLER_AGENT,
		ExpectedBoundAgentId: agent2ID, ExpectedProfileSessionId: "gen-2",
	}))
	wFailover, doneFailover := startBrowserWatchStream(t, d, agent2, tabID)
	require.NoError(t, svc.transferFailoverState(t.Context(), failoverRow, &v1.FailoverAgentResponse{ReplacedAgentId: agent2ID}))
	waitStreamEnded(wFailover, doneFailover, "failover")
	assert.Equal(t, v1.BrowserController_BROWSER_CONTROLLER_USER, session.Controller())
	assertDenied(agent2, "old agent after failover")
	assertDenied(agent3, "replacement agent after failover")
	requireBrowserAllowed(t, callBrowser(t, d, owner, actProc, browserRequest(actProc, tabID)), "owner act immediately after failover")
	requireBrowserAllowed(t, callBrowser(t, d, owner, inputProc, browserRequest(inputProc, tabID)), "owner input immediately after failover")
}

func TestBrowserProfilePrivatePayloadOmissionAndLayoutVisibility(t *testing.T) {
	t.Parallel()
	hub := newRecoveryPublicationHub(t)
	svc, d, _ := setupBrowserService(t)
	owner := browserUserCaller()
	const registerProc = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	const getPayloadProc = leapmuxv1connect.WorkerPrivateServiceGetTabPayloadProcedure

	const profileID = "profile-private"
	const profiledTabID = "browser-profiled"
	const ephemeralTabID = "browser-ephemeral"
	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: profileID, OwnerUserID: owner.UserID.String(), Name: "Private",
	})
	require.NoError(t, err)

	profiledPayload := browserTabPayload("https://example.com/private", "", "")
	profiledPayload.GetBrowser().ProfileId = profileID
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest(profiledTabID, profiledPayload)))
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest(ephemeralTabID, browserTabPayload("https://example.com/ephemeral", "", ""))))

	// Publish the profiled tab in the Hub layout and verify normal layout still lists it.
	_, err = hub.engine.PublishTab(t.Context(), hub.owner, hub.workerID, &v1.TabPublication{
		Creation: hub.intent(profiledTabID),
		TabType:  v1.TabType_TAB_TYPE_BROWSER,
	}, nil)
	require.NoError(t, err)
	layoutTabs := hub.tabs(t)
	require.Contains(t, layoutTabs, profiledTabID)
	assert.Equal(t, v1.TabType_TAB_TYPE_BROWSER, layoutTabs[profiledTabID].GetTab().GetTabType())

	delegated := channel.NewCaller(owner.UserID, mustScopes("worker:read browser:read workspace:read").Close())
	delegated.RelayWorkerID = "worker-2"
	delegated.ChannelLifetime = channel.NewChannelLifetime(t.Context())

	// 1. Generic GetTabPayload lookup: delegated browser:read sees ephemeral tab, omits profiled tab.
	requireNoRejection(t, callBrowser(t, d, owner, getPayloadProc, &v1.GetTabPayloadRequest{TabId: profiledTabID}))
	requireNoRejection(t, callBrowser(t, d, delegated, getPayloadProc, &v1.GetTabPayloadRequest{TabId: ephemeralTabID}))
	requireRejection(t, callBrowser(t, d, delegated, getPayloadProc, &v1.GetTabPayloadRequest{TabId: profiledTabID}), codes.NotFound)

	// 2. Snapshot (WatchWorkerPrivateEvents TAB_PAYLOADS): delegated caller gets ephemeral tab only; direct owner gets both.
	collectPayloadIDs := func(events []*v1.WorkerPrivateEvent) []string {
		var ids []string
		for _, evt := range events {
			if r := evt.GetStateUpdate().GetTabPayloadRegistered(); r != nil {
				ids = append(ids, r.GetTabId())
			}
			for _, u := range evt.GetStateBatch().GetUpdates() {
				if r := u.GetTabPayloadRegistered(); r != nil {
					ids = append(ids, r.GetTabId())
				}
			}
		}
		return ids
	}
	snapReq := &v1.WatchWorkerPrivateEventsRequest{
		BatchSnapshot: true,
		Domains:       []v1.WorkerStateDomain{v1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS},
	}
	ownerSnapIDs := collectPayloadIDs(privateBootstrapFrames(t, d, owner, snapReq))
	assert.ElementsMatch(t, []string{profiledTabID, ephemeralTabID}, ownerSnapIDs)
	delegatedSnapIDs := collectPayloadIDs(privateBootstrapFrames(t, d, delegated, snapReq))
	assert.Equal(t, []string{ephemeralTabID}, delegatedSnapIDs)

	// 3. Replay of buffered TabPayloadRegistered updates during SnapshotAndSubscribe omits profiled payload for delegated callers.
	ctx, cancel := context.WithCancel(testutil.DeadlineContext(t))
	defer cancel()
	snapStarted := make(chan struct{})
	releaseSnap := make(chan struct{})
	var replayIDs []string
	done := make(chan error, 1)
	go func() {
		done <- svc.PrivateEvents.SnapshotAndSubscribe(ctx, owner.UserID,
			PrivateSubscribeOptions{
				Domains: map[v1.WorkerStateDomain]bool{v1.WorkerStateDomain_WORKER_STATE_DOMAIN_TAB_PAYLOADS: true},
				Visible: func(evt *v1.WorkerPrivateEvent) bool { return privateEventVisible(delegated, evt) },
			},
			func(_ context.Context, _ userid.UserID) (PrivateSnapshotResult, error) {
				close(snapStarted)
				<-releaseSnap
				return PrivateSnapshotResult{}, nil
			},
			func(_ context.Context, evt *v1.WorkerPrivateEvent) error {
				if r := evt.GetStateUpdate().GetTabPayloadRegistered(); r != nil {
					replayIDs = append(replayIDs, r.GetTabId())
					if r.GetTabId() == "replay-ephemeral" {
						cancel()
					}
				}
				return nil
			})
	}()
	<-snapStarted
	svc.TabPayloads.publishRegistered(owner.UserID, "replay-profiled", profiledPayload)
	svc.TabPayloads.publishRegistered(owner.UserID, "replay-ephemeral", browserTabPayload("https://example.com/replay", "", ""))
	close(releaseSnap)
	require.NoError(t, <-done)
	assert.Equal(t, []string{"replay-ephemeral"}, replayIDs)
}

func TestBrowserProfileNonLiveOwnerRefusedOnBindAndFastInput(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	owner := browserUserCaller()
	nonLiveDirect := owner
	nonLiveDirect.ChannelLifetime = nil
	require.False(t, nonLiveDirect.IsLiveDirectAccount())

	const registerProc = leapmuxv1connect.WorkerPrivateServiceRegisterTabPayloadProcedure
	const bindProc = leapmuxv1connect.WorkerBrowserServiceBindBrowserTabProcedure
	const inputProc = leapmuxv1connect.WorkerBrowserServiceSendBrowserInputProcedure

	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: "prof-live", OwnerUserID: owner.UserID.String(), Name: "LiveOnly",
	})
	require.NoError(t, err)
	require.NoError(t, svc.Queries.CreateAgent(t.Context(), db.CreateAgentParams{
		ID: "bind-agent", WorkingDir: t.TempDir(), AgentProvider: v1.AgentProvider_AGENT_PROVIDER_CODEX,
	}))

	payload := browserTabPayload("https://example.com/profiled", "", "")
	payload.GetBrowser().ProfileId = "prof-live"
	requireNoRejection(t, callBrowser(t, d, owner, registerProc, registerBrowserRequest("prof-live-tab", payload)))
	_ = openBrowserSession(t, d, fake, "prof-live-tab")

	// Warm the fast-input metadata cache via a live direct owner input.
	requireNoRejection(t, callBrowser(t, d, owner, inputProc, &v1.SendBrowserInputRequest{
		TabId: "prof-live-tab", ViewerId: "viewer-1", Seq: 1,
	}))

	// A non-live direct caller must be refused on both BindBrowserTab and fast-path SendBrowserInput.
	requireBrowserCode(t, callBrowser(t, d, nonLiveDirect, bindProc, &v1.BindBrowserTabRequest{
		TabId: "prof-live-tab", AgentId: "bind-agent",
	}), codes.PermissionDenied, "live direct account")
	requireBrowserCode(t, callBrowser(t, d, nonLiveDirect, inputProc, &v1.SendBrowserInputRequest{
		TabId: "prof-live-tab", ViewerId: "viewer-1", Seq: 2,
	}), codes.PermissionDenied, "handed back")
}

func TestPublishBrowserProfilesChangedIgnoresNilPrivateEvents(t *testing.T) {
	t.Parallel()
	var svc Service
	assert.NotPanics(t, func() {
		svc.publishBrowserProfilesChanged(browserUserCaller().UserID)
	})
}

func TestListBrowserProfilesOmitsDeletingProfiles(t *testing.T) {
	t.Parallel()
	svc, _, _ := setupBrowserService(t)
	owner := browserUserCaller().UserID.String()
	_, err := svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: "prof-keep", OwnerUserID: owner, Name: "Keep",
	})
	require.NoError(t, err)
	_, err = svc.Queries.InsertBrowserProfile(t.Context(), db.InsertBrowserProfileParams{
		ID: "prof-deleting", OwnerUserID: owner, Name: "Deleting",
	})
	require.NoError(t, err)
	_, err = svc.DB.ExecContext(t.Context(), `UPDATE browser_profiles SET deleting = TRUE WHERE id = 'prof-deleting'`)
	require.NoError(t, err)

	rows, err := svc.Queries.ListBrowserProfiles(t.Context(), owner)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "prof-keep", rows[0].BrowserProfile.ID)
}
