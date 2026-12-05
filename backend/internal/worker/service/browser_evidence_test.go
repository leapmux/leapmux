package service

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/proto"

	leapmuxv1 "github.com/leapmux/leapmux/generated/proto/leapmux/v1"
	"github.com/leapmux/leapmux/generated/proto/leapmux/v1/leapmuxv1connect"
	"github.com/leapmux/leapmux/internal/util/userid"
	"github.com/leapmux/leapmux/internal/worker/channel"
)

// inspectBrowser runs an InspectBrowser query and decodes its answer.
func inspectBrowser(t *testing.T, d *testServiceDispatcher, caller channel.Caller, req *leapmuxv1.InspectBrowserRequest) *leapmuxv1.InspectBrowserResponse {
	t.Helper()
	w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceInspectBrowserProcedure, req)
	require.Zero(t, browserAnswerError(w).code, browserAnswerError(w).message)
	responses := w.responsesSnapshot()
	require.Len(t, responses, 1)
	var resp leapmuxv1.InspectBrowserResponse
	require.NoError(t, proto.Unmarshal(responses[0].GetPayload(), &resp))
	return &resp
}

func TestBrowserActivityQueryAndARefusedUploadInTheLog(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	svc.DataDir = t.TempDir()
	seedUploadingAgent(t, svc, "agent-tab")
	registerStoredBrowserTab(t, svc, "b-log", "agent-tab")

	// The service refuses the upload before the session runs it; the log
	// still holds it, with the refusal.
	w := callBrowser(t, d, browserAgentCaller("agent-tab"), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, uploadRequest("b-log", "/etc/passwd"))
	refusal := browserAnswerError(w)
	require.Equal(t, int32(codes.FailedPrecondition), refusal.code)

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-log"},
		Query:  &leapmuxv1.InspectBrowserRequest_Activity{Activity: &leapmuxv1.BrowserActivityQuery{}},
	})
	entries := resp.GetActivity().GetEntries()
	require.Len(t, entries, 1)
	assert.Equal(t, "agent-tab", entries[0].GetAgentId())
	assert.Equal(t, refusal.message, entries[0].GetResult())
	assert.Empty(t, fake.session("b-log").actions(), "the refused upload reached no page")
	assert.Equal(t, "b-log", resp.GetTarget().GetTabId())
}

func TestBrowserRecordingsQueryAndRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-rec", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-rec")
	session.mu.Lock()
	session.recordings = []*leapmuxv1.BrowserRecording{{RecordingId: "abc123", FrameCount: 2}}
	session.mu.Unlock()

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-rec"},
		Query:  &leapmuxv1.InspectBrowserRequest_Recordings{Recordings: &leapmuxv1.BrowserRecordingsQuery{}},
	})
	require.Len(t, resp.GetRecordings().GetRecordings(), 1)
	assert.Equal(t, "abc123", resp.GetRecordings().GetRecordings()[0].GetRecordingId())

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure, &leapmuxv1.ReadBrowserRecordingRequest{TabId: "b-rec", RecordingId: "abc123"})
	requireBrowserAllowed(t, w, "a user's read")
	var read leapmuxv1.ReadBrowserRecordingResponse
	require.NoError(t, proto.Unmarshal(w.responsesSnapshot()[0].GetPayload(), &read))
	assert.True(t, read.GetEnd())

	request := &leapmuxv1.ReadBrowserRecordingRequest{TabId: "b-rec", RecordingId: "abc123"}
	method := leapmuxv1connect.WorkerBrowserServiceReadBrowserRecordingProcedure
	requireNoRejection(t, callBrowser(t, d, browserAgentCaller("other-agent"), method, request))
	foreign := channel.NewCaller(userid.MustNew("another-user"), mustScopes("browser:read"))
	requireBrowserCode(t, callBrowser(t, d, foreign, method, request), codes.PermissionDenied, workerOwnerDenial)
	session.mu.Lock()
	assert.Equal(t, []string{"abc123", "abc123"}, session.recordingReads)
	session.mu.Unlock()
}

func TestBrowserAUsersRecordStartWhileAnAgentControls(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-ctl", "agent-tab")
	start := &leapmuxv1.ActOnBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-ctl"},
		Action: &leapmuxv1.ActOnBrowserRequest_Record{Record: &leapmuxv1.BrowserRecordAction{Operation: leapmuxv1.BrowserRecordOperation_BROWSER_RECORD_OPERATION_START}},
	}
	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceActOnBrowserProcedure, start)
	requireBrowserAllowed(t, w, "a user's record start")
	session := fake.session("b-ctl")
	require.Equal(t, leapmuxv1.BrowserController_BROWSER_CONTROLLER_AGENT, session.Controller())
	require.Len(t, session.actions(), 1)
	assert.NotNil(t, session.actions()[0].GetRecord())
}

func TestBrowserDownloadsQueryAndRead(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-dl", "agent-tab")
	session := openBrowserSession(t, d, fake, "b-dl")
	session.mu.Lock()
	session.downloads = []*leapmuxv1.BrowserDownload{{DownloadId: "dl1", FileName: "report.pdf", Complete: true, Path: "/data/browser/downloads/b-dl/report.pdf"}}
	session.mu.Unlock()

	resp := inspectBrowser(t, d, browserAgentCaller("agent-tab"), &leapmuxv1.InspectBrowserRequest{
		Target: &leapmuxv1.BrowserTarget{TabId: "b-dl"},
		Query:  &leapmuxv1.InspectBrowserRequest_Downloads{Downloads: &leapmuxv1.BrowserDownloadsQuery{}},
	})
	require.Len(t, resp.GetDownloads().GetDownloads(), 1)
	assert.Equal(t, "report.pdf", resp.GetDownloads().GetDownloads()[0].GetFileName())

	for _, caller := range []channel.Caller{browserUserCaller(), browserAgentCaller("agent-tab"), browserAgentCaller("other-agent")} {
		w := callBrowser(t, d, caller, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
		requireBrowserAllowed(t, w, "a read of the tab's download")
	}
	foreign := channel.NewCaller(userid.MustNew("another-user"), mustScopes("browser:read"))
	w := callBrowser(t, d, foreign, leapmuxv1connect.WorkerBrowserServiceReadBrowserDownloadProcedure, &leapmuxv1.ReadBrowserDownloadRequest{TabId: "b-dl", DownloadId: "dl1"})
	requireBrowserCode(t, w, codes.PermissionDenied, workerOwnerDenial)
	session.mu.Lock()
	assert.Equal(t, []string{"dl1", "dl1", "dl1"}, session.downloadReads)
	session.mu.Unlock()
}

func TestBrowserProvideFilesNeedsTheUsersControl(t *testing.T) {
	t.Parallel()
	svc, d, fake := setupBrowserService(t)
	registerStoredBrowserTab(t, svc, "b-files", "agent-tab")
	req := &leapmuxv1.ProvideBrowserFilesRequest{TabId: "b-files", ChooserId: "chooser1", Files: []*leapmuxv1.BrowserProvidedFile{{FileName: "a.txt", Data: []byte("x")}}}

	w := callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, req)
	requireBrowserCode(t, w, codes.FailedPrecondition, "take control first")
	session := fake.session("b-files")
	session.SetController(leapmuxv1.BrowserController_BROWSER_CONTROLLER_USER)
	w = callBrowser(t, d, browserUserCaller(), leapmuxv1connect.WorkerBrowserServiceProvideBrowserFilesProcedure, req)
	requireBrowserAllowed(t, w, "the user's files")
	session.mu.Lock()
	require.Len(t, session.provided, 1)
	assert.Equal(t, "chooser1", session.provided[0].GetChooserId())
	session.mu.Unlock()
	fake.mu.Lock()
	assert.Zero(t, fake.holds, "the call released its hold")
	fake.mu.Unlock()
}

func TestBrowserCloseStopsAnActiveUserRecording(t *testing.T) {
	t.Parallel()
	for _, kind := range []leapmuxv1.TabType{leapmuxv1.TabType_TAB_TYPE_BROWSER, leapmuxv1.TabType_TAB_TYPE_FILE} {
		t.Run(kind.String(), func(t *testing.T) {
			svc, d, fake := setupBrowserService(t)
			const tabID = "b-mine"
			registerStoredBrowserTab(t, svc, tabID, "agent-tab")
			session := openBrowserSession(t, d, fake, tabID)
			session.setUserRecording(true)
			agent := browserAgentCaller("agent-tab")
			tab := &leapmuxv1.TabIdent{TabType: leapmuxv1.TabType_TAB_TYPE_BROWSER, TabId: tabID}
			inspect := callBrowser(t, d, agent, leapmuxv1connect.WorkerGitServiceInspectLastTabCloseProcedure, &leapmuxv1.InspectLastTabCloseRequest{Tab: tab})
			requireNoRejection(t, inspect)
			inspect = callBrowser(t, d, agent, leapmuxv1connect.WorkerGitServiceInspectTabsCloseProcedure, &leapmuxv1.InspectTabsCloseRequest{Tabs: []*leapmuxv1.TabIdent{tab}})
			requireNoRejection(t, inspect)
			assert.True(t, session.UserIsRecording(), "inspection leaves recording active")

			closed := callBrowser(t, d, agent, leapmuxv1connect.WorkerTabServiceCloseTabProcedure, closeBrowserRequest(tabID, kind))
			requireNoRejection(t, closed)
			assert.Nil(t, fake.session(tabID))
			assert.False(t, session.UserIsRecording())
			_, err := svc.TabPayloads.Get(t.Context(), "user-1", tabID)
			require.ErrorIs(t, err, ErrTabPayloadNotFound)
		})
	}
}
